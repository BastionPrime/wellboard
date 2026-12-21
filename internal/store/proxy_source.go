package store

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"syscall"

	"github.com/wellboard/wellboard/internal/model"
)

const (
	// proxySourceLimit caps one closed server-parameter file (WB-05).
	proxySourceLimit = 1 << 20
	// proxySourceQuota caps the whole closed store.
	proxySourceQuota = 8 << 20
	// Closed parameters carry secrets: files are 0600 (durable's temp
	// files) and the whole directory tree stays 0700.
	proxyDirMode = 0o700
)

// proxyRefPattern is the on-disk name: a fresh model.NewID() per call,
// 32 lower hex characters, no prefix.
var proxyRefPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

// ErrProxySource marks unusable closed server parameters: not a JSON
// object, a bad ref, or a tampered store directory.
var ErrProxySource = errors.New("closed proxy parameters rejected")

// PutProxySource stores closed server parameters (the raw JSON published
// behind a server SecretRef) and returns a fresh opaque reference. Every
// call gets a new random ref, so nothing on disk identifies the profile,
// server or owner and there is no overwrite path. When to drop the
// reference is the caller's decision.
//
// The payload must be a JSON object (model.StrictJSON, which also rejects
// duplicate and uppercase keys); the profile protocol itself is validated
// later by the profile helper. The write is durable and leaves no partial
// file: bytes land in a 0600 temp file that is fsynced and renamed into
// place, and the directory entry is fsynced afterwards. A tampered
// directory (symlink or non-directory on the path) fails the put instead
// of writing elsewhere. Closed parameters are never logged: errors carry
// no payload.
func (v Vault) PutProxySource(data []byte) (string, error) {
	if len(data) > proxySourceLimit {
		return "", fmt.Errorf("%w: %d bytes > %d", ErrProxySource, len(data), proxySourceLimit)
	}
	var object map[string]json.RawMessage
	if !model.StrictJSON(data, &object) {
		return "", fmt.Errorf("%w: not a JSON object", ErrProxySource)
	}
	dir, err := v.proxyDir()
	if err != nil {
		return "", err
	}
	if err := v.proxyQuota(int64(len(data))); err != nil {
		return "", err
	}
	for {
		ref := model.NewID()
		path := filepath.Join(dir, ref)
		// Lstat, not Stat: a symlink occupying the name must fail the
		// put, not be followed or replaced.
		if _, err := os.Lstat(path); err == nil {
			continue // draw a fresh ref on a generated collision
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		return ref, durable(dir, ref, data)
	}
}

// Compare only the previous private reference of this server. Never search
// other profiles or expose a deterministic fingerprint of the parameters.
func (v Vault) SameProxySource(ref string, data []byte) (bool, error) {
	if !validProxyRef(ref) || len(data) > proxySourceLimit {
		return false, nil
	}
	root := filepath.Dir(v.Root)
	dir := filepath.Join(root, "sources", "proxies")
	if err := privateTree(dir, root); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, ErrProxySource
	}
	path := filepath.Join(dir, ref)
	st, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != fileMode {
		return false, ErrProxySource
	}
	if st.Size() != int64(len(data)) {
		return false, nil
	}
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return false, ErrProxySource
	}
	defer file.Close()
	actual, err := file.Stat()
	if err != nil || !os.SameFile(st, actual) || actual.Mode().Perm() != fileMode {
		return false, ErrProxySource
	}
	prior, err := io.ReadAll(io.LimitReader(file, int64(len(data))+1))
	if err != nil {
		return false, ErrProxySource
	}
	return subtle.ConstantTimeCompare(prior, data) == 1, nil
}

// DropProxySource removes an unpublished closed-parameter file. Dropping
// an already absent ref succeeds, so drop-then-crash counts as done. A
// syntactically invalid ref is an error even then: it can never have been
// produced by PutProxySource.
func (v Vault) DropProxySource(ref string) error {
	if !validProxyRef(ref) {
		return fmt.Errorf("%w: bad ref", ErrProxySource)
	}
	dir, err := v.proxyDir()
	if err != nil {
		return err
	}
	err = os.Remove(filepath.Join(dir, ref))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// proxyDir returns .../sources/proxies under the state root (v.Root is
// /etc/wellboard/profiles; the profile helper reads the sibling tree).
func (v Vault) proxyDir() (string, error) {
	dir := filepath.Join(filepath.Dir(v.Root), "sources", "proxies")
	if err := os.MkdirAll(dir, proxyDirMode); err != nil {
		return "", err
	}
	if err := privateTree(dir, filepath.Dir(v.Root)); err != nil {
		return "", err
	}
	return dir, nil
}

// proxyQuota returns ErrQuota when the stored files plus the reserve
// would exceed the store quota.
func (v Vault) proxyQuota(reserve int64) error {
	dir, err := v.proxyDir()
	if err != nil {
		return err
	}
	var total int64
	err = fs.WalkDir(os.DirFS(dir), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		total += info.Size()
		return nil
	})
	if err != nil {
		return err
	}
	if total+reserve > proxySourceQuota {
		return ErrQuota
	}
	return nil
}

// privateTree checks every component of dir below root is a real
// directory with closed permissions, so a planted symlink or a widened
// directory fails closed. root itself is trusted (no permission check,
// only the IsDir guard on the way up).
func privateTree(dir, root string) error {
	for {
		info, err := os.Lstat(dir)
		if err != nil {
			return err
		}
		// Lstat: a symlink component is not a directory.
		if !info.IsDir() {
			return fmt.Errorf("%w: %s", ErrProxySource, dir)
		}
		if dir == root || filepath.Dir(dir) == dir {
			return nil
		}
		if info.Mode().Perm() != proxyDirMode {
			return fmt.Errorf("%w: %s", ErrProxySource, dir)
		}
		dir = filepath.Dir(dir)
	}
}

// validProxyRef accepts only refs this store can have issued: 32 lower
// hex characters, no separators or path elements.
func validProxyRef(ref string) bool {
	return len(ref) == 32 && proxyRefPattern.MatchString(ref) &&
		filepath.IsLocal(ref) && filepath.Base(ref) == ref
}
