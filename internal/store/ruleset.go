package store

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/wellboard/wellboard/internal/model"
)

func ruleRef(ref string) bool {
	return strings.HasPrefix(ref, "rs_") && validProxyRef(strings.TrimPrefix(ref, "rs_"))
}

func (v Vault) PutRuleSet(data []byte) (string, error) {
	if len(data) == 0 || len(data) > 1<<20 {
		return "", ErrQuota
	}
	root := filepath.Dir(v.Root)
	dir := filepath.Join(root, "sources")
	if !filepath.IsAbs(root) || privateTree(dir, root) != nil {
		return "", ErrProxySource
	}
	ref := "rs_" + model.NewID()
	if _, err := os.Lstat(filepath.Join(dir, ref)); !errors.Is(err, os.ErrNotExist) {
		return "", ErrProxySource
	}
	if err := durable(dir, ref, data); err != nil {
		return "", err
	}
	return ref, nil
}

// DropRuleSet is for unpublished or already retired refs. The caller must
// exclude refs still used by a profile before dropping them.
func (v Vault) DropRuleSet(ref, digest string) error {
	root := filepath.Dir(v.Root)
	if !ruleRef(ref) || !validRuleDigest(digest) || !filepath.IsAbs(v.Root) || filepath.Clean(v.Root) != v.Root || privateTree(root, root) != nil {
		return ErrProxySource
	}
	dir := filepath.Join(root, "sources")
	if err := privateTree(dir, root); err == nil {
		if err := dropRulePayload(dir, ref, digest); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return ErrProxySource
	}
	// The payload may already have been unlinked by an interrupted attempt.
	return v.dropRuleOrigin(ref)
}

func dropRulePayload(dir, ref, digest string) error {
	path := filepath.Join(dir, ref)
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return syncRuleDir(dir, ErrProxySource)
	}
	if err != nil {
		return ErrProxySource
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != fileMode || st.Size() > 1<<20 || st.Sys().(*syscall.Stat_t).Nlink != 1 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return ErrProxySource
	}
	data, err := io.ReadAll(io.LimitReader(f, 1<<20+1))
	if err != nil || int64(len(data)) != st.Size() || Digest(data) != digest {
		return ErrProxySource
	}
	return unlinkRuleFile(dir, ref, st, ErrProxySource)
}

func validRuleDigest(digest string) bool {
	return len(digest) == 64 && validProxyRef(digest[:32]) && validProxyRef(digest[32:])
}

func unlinkRuleFile(dir, ref string, st os.FileInfo, rejected error) error {
	path := filepath.Join(dir, ref)
	now, err := os.Lstat(path)
	if err != nil || !os.SameFile(st, now) || os.Remove(path) != nil {
		return rejected
	}
	return syncRuleDir(dir, rejected)
}

type ruleDirSyncError struct{ rejected, cause error }

func (e *ruleDirSyncError) Error() string   { return e.rejected.Error() + ": directory sync failed" }
func (e *ruleDirSyncError) Unwrap() []error { return []error{e.rejected, e.cause} }

func syncRuleDir(dir string, rejected error) error {
	d, err := os.Open(dir)
	if err != nil {
		return &ruleDirSyncError{rejected, err}
	}
	defer d.Close()
	if err := d.Sync(); err != nil {
		return &ruleDirSyncError{rejected, err}
	}
	return nil
}
