package migration

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/wellboard/wellboard/internal/backup"
	"golang.org/x/sys/unix"
)

const (
	treeProduct     = "wellboard-offline-data-v1"
	treeChunk       = 1 << 20
	treeHeaderLimit = 2 << 20
)

func (tree manualTree) paths() ([]string, error) {
	if len(tree) > manualTreeEntries || tree["wellboard"].Mode != os.ModeDir|0700 || !tree["nikki"].Mode.IsDir() || tree["wellboard/state.json"].Size <= 0 || tree["nikki/run/config.yaml"].Size <= 0 {
		return nil, ErrSnapshot
	}
	names := make([]string, 0, len(tree))
	left := int64(manualTreeBytes)
	for name, item := range tree {
		if len(name) > 1024 || !utf8.ValidString(name) || strings.ContainsAny(name, "\x00\r\n") || strings.Count(name, "/") > 24 || !filepath.IsLocal(name) || filepath.Clean(name) != name {
			return nil, ErrSnapshot
		}
		if name != "wellboard" && name != "nikki" && ((!strings.HasPrefix(name, "wellboard/") && !strings.HasPrefix(name, "nikki/")) || !tree[filepath.Dir(name)].Mode.IsDir()) {
			return nil, ErrSnapshot
		}
		if item.Mode & ^(os.ModeDir|0755) != 0 || item.Size < 0 || item.Size > left {
			return nil, ErrSnapshot
		}
		if item.Mode.IsDir() {
			if item.Size != 0 || item.Digest != "" || item.Mode.Perm()&0700 != 0700 {
				return nil, ErrSnapshot
			}
		} else if len(item.Digest) != 64 || item.Mode.Perm()&0400 == 0 {
			return nil, ErrSnapshot
		}
		left -= item.Size
		names = append(names, name)
	}
	sort.Strings(names)
	return names, nil
}

// The sealed manifest holds a fresh per-archive key. Sorted paths and file sizes
// fix the order and lengths of every authenticated block, including the last.
type treeStream struct {
	aead   cipher.AEAD
	serial uint64
	buf    []byte
}

func newTreeStream(key []byte) (*treeStream, error) {
	if len(key) != 32 {
		return nil, ErrSnapshot
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, ErrSnapshot
	}
	a, err := cipher.NewGCM(block)
	if err != nil {
		return nil, ErrSnapshot
	}
	return &treeStream{aead: a, buf: make([]byte, treeChunk+a.Overhead())}, nil
}
func (s *treeStream) copy(out io.Writer, in io.Reader, size int64, seal bool) error {
	for size > 0 {
		n := int(min(size, treeChunk))
		size -= int64(n)
		var nonce [12]byte
		binary.BigEndian.PutUint64(nonce[4:], s.serial)
		s.serial++
		if !seal {
			n += s.aead.Overhead()
		}
		if _, err := io.ReadFull(in, s.buf[:n]); err != nil {
			return ErrSnapshot
		}
		var block []byte
		if seal {
			block = s.aead.Seal(s.buf[:0], nonce[:], s.buf[:n], nil)
		} else {
			var err error
			block, err = s.aead.Open(s.buf[:0], nonce[:], s.buf[:n], nil)
			if err != nil {
				return ErrSnapshot
			}
		}
		if wrote, err := out.Write(block); err != nil || wrote != len(block) {
			return ErrSnapshot
		}
	}
	return nil
}

func writeTreeData(root, out *os.File, tree manualTree, names []string, password []byte) error {
	raw, err := json.Marshal(tree)
	if err != nil {
		return ErrSnapshot
	}
	defer clear(raw)
	key := make([]byte, 32)
	defer clear(key)
	if _, err = rand.Read(key); err != nil {
		return ErrSnapshot
	}
	header, err := backup.Seal(backup.Bundle{Product: treeProduct, Schema: 1, Created: time.Now().UTC(), Entities: raw, Secrets: map[string][]byte{"data": key}}, password)
	if err != nil || len(header) > treeHeaderLimit || binary.Write(out, binary.BigEndian, uint32(len(header))) != nil {
		return ErrSnapshot
	}
	if _, err = out.Write(header); err != nil {
		return ErrSnapshot
	}
	stream, err := newTreeStream(key)
	if err != nil {
		return err
	}
	defer clear(stream.buf)
	for _, name := range names {
		item := tree[name]
		if item.Mode.IsDir() {
			continue
		}
		fd, err := unix.Openat2(int(root.Fd()), name, &unix.OpenHow{Flags: unix.O_RDONLY | unix.O_NONBLOCK | unix.O_CLOEXEC | unix.O_NOFOLLOW, Resolve: unix.RESOLVE_NO_XDEV | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_BENEATH})
		if err != nil {
			return ErrSnapshot
		}
		f := os.NewFile(uintptr(fd), name)
		st, err := f.Stat()
		if err != nil || st.Mode() != item.Mode || st.Size() != item.Size || st.Sys().(*syscall.Stat_t).Nlink != 1 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) || st.Sys().(*syscall.Stat_t).Gid != uint32(os.Getegid()) {
			f.Close()
			return ErrManualTreeChanged
		}
		err = stream.copy(out, f, item.Size, true)
		f.Close()
		if err != nil {
			return err
		}
	}
	return out.Sync()
}

func (tree manualTree) fitsAt(dir string, archive bool) bool {
	var fs unix.Statfs_t
	if unix.Statfs(dir, &fs) != nil || fs.Bsize < 512 || fs.Bsize > 65536 || fs.Flags&unix.ST_RDONLY != 0 {
		return false
	}
	block := uint64(fs.Bsize)
	need := uint64(32<<20) + block*uint64(len(tree)+2)
	if archive {
		need += treeHeaderLimit + 1<<20
	}
	for _, item := range tree {
		need += uint64(item.Size)
	}
	if uint64(fs.Bavail) <= need/block {
		return false
	}
	if fs.Type != unix.TMPFS_MAGIC && fs.Type != unix.RAMFS_MAGIC {
		return true
	}
	var mem unix.Sysinfo_t
	if unix.Sysinfo(&mem) != nil {
		return false
	}
	return manualMemoryFits(dir, archive, fs, mem, need+manualRAMReserve)
}

func backupManualTree(etc, archive string, password []byte) error {
	if !restorePassword104(password) || !manualUCIOutput(archive) || strings.HasPrefix(archive, etc+"/") {
		return ErrSnapshot
	}
	if _, err := os.Lstat(archive); !errors.Is(err, os.ErrNotExist) {
		return ErrSnapshot
	}
	tree, err := scanManualTree(etc)
	if err != nil {
		return err
	}
	names, err := tree.paths()
	if err != nil {
		return err
	}
	root, err := os.OpenFile(etc, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return ErrSnapshot
	}
	defer root.Close()
	parent := filepath.Dir(archive)
	if !tree.fitsAt(parent, true) || !tree.fitsAt("/tmp", false) {
		return ErrUpgradeSpace104
	}
	out, err := os.CreateTemp(parent, ".manual-tree-*")
	if err != nil {
		return ErrSnapshot
	}
	defer os.Remove(out.Name())
	err = writeTreeData(root, out, tree, names, password)
	closeErr := out.Close()
	if errors.Is(err, ErrManualTreeChanged) {
		return err
	}
	if err != nil || closeErr != nil {
		return ErrSnapshot
	}
	tmp, err := os.MkdirTemp("/tmp", "wb-tree-check-*")
	if err != nil {
		return ErrSnapshot
	}
	dest := filepath.Join(tmp, "offline")
	err = restoreManualTree(out.Name(), dest, password)
	if os.RemoveAll(tmp) != nil {
		return ErrSnapshot
	}
	if err != nil {
		return err
	}
	current, err := scanManualTree(etc)
	if err != nil || !maps.Equal(tree, current) {
		return ErrManualTreeChanged
	}
	if unix.Renameat2(unix.AT_FDCWD, out.Name(), unix.AT_FDCWD, archive, unix.RENAME_NOREPLACE) != nil {
		return ErrSnapshot
	}
	if sync104(parent) != nil {
		return ErrSnapshotPublished
	}
	return nil
}

func restoreManualTree(archive, dest string, password []byte) error {
	return restoreManualTreeSelected(archive, dest, password, nil)
}

// A retry may skip writing a whole root only after comparing it to the sealed manifest.
// Every block is still authenticated, including the roots already in place.
func restoreManualTreeSelected(archive, dest string, password []byte, selectRoots func(manualTree) (map[string]bool, error)) error {
	return processManualTree(archive, dest, password, selectRoots, false)
}

func processManualTree(archive, dest string, password []byte, selectRoots func(manualTree) (map[string]bool, error), verifyOnly bool) error {
	return processStoppedTree(archive, dest, password, selectRoots, verifyOnly, manualShutdown{})
}

func processStoppedTree(archive, dest string, password []byte, selectRoots func(manualTree) (map[string]bool, error), verifyOnly bool, change manualShutdown) error {
	if !restorePassword104(password) || !manualUCIOutput(archive) || !manualUCIOutput(dest) || dest == "/etc" || strings.HasPrefix(dest, "/etc/") {
		return ErrSnapshot
	}
	_, statErr := os.Lstat(dest)
	resume := statErr == nil && selectRoots != nil && privateDir(dest)
	if !resume && (verifyOnly || !errors.Is(statErr, os.ErrNotExist)) {
		return ErrSnapshot
	}
	in, err := os.OpenFile(archive, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return ErrSnapshot
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil || st.Mode() != 0600 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) || st.Sys().(*syscall.Stat_t).Nlink != 1 || st.Size() > manualTreeBytes+treeHeaderLimit+(1<<20) {
		return ErrSnapshot
	}
	var n uint32
	if binary.Read(in, binary.BigEndian, &n) != nil || n == 0 || n > treeHeaderLimit || int64(n) > st.Size()-4 {
		return ErrSnapshot
	}
	header := make([]byte, n)
	if _, err = io.ReadFull(in, header); err != nil {
		return ErrSnapshot
	}
	b, err := backup.Open(header, password)
	defer clearBundle104(b)
	if err != nil || b.Product != treeProduct || b.Schema != 1 || len(b.Secrets) != 1 || len(b.Dependencies) != 0 {
		return ErrSnapshot
	}
	var tree manualTree
	if json.Unmarshal(b.Entities, &tree) != nil {
		return ErrSnapshot
	}
	if len(tree) > manualTreeEntries {
		return ErrSnapshot
	}
	canonical, err := json.Marshal(tree)
	if err != nil || !bytes.Equal(canonical, b.Entities) {
		return ErrSnapshot
	}
	names, err := tree.paths()
	if err != nil {
		return err
	}
	// Block sizes and digests always come from the original authenticated manifest.
	target := tree
	if change.Line != "" || change.hasCache() {
		if !change.validAppend() || tree[legacyManagerLog] != change.Before {
			return ErrManualTreeChanged
		}
		target = maps.Clone(tree)
		target[legacyManagerLog] = change.After
		if change.hasCache() {
			after, ok := change.cacheTarget(tree[shutdownCachePath])
			if !ok {
				return ErrManualTreeChanged
			}
			target[shutdownCachePath] = after
		}
		if _, err := target.paths(); err != nil {
			return err
		}
	}
	selected := target
	if selectRoots != nil {
		roots, err := selectRoots(target)
		if err != nil {
			return err
		}
		selected = manualTree{}
		for name, item := range target {
			root, _, _ := strings.Cut(name, "/")
			if roots[root] {
				selected[name] = item
			}
		}
	}
	if !resume && len(selected) > 0 && !selected.fitsAt(filepath.Dir(dest), false) {
		return ErrUpgradeSpace104
	}
	stream, err := newTreeStream(b.Secrets["data"])
	if err != nil {
		return err
	}
	defer clear(stream.buf)
	prepare := func(stage string, _ map[string][]byte, _ backup.Bundle) (Inventory104, error) {
		var empty Inventory104
		for _, name := range names {
			item := tree[name]
			if name == shutdownCachePath && change.hasCache() {
				if err := change.processCache(stream, in, stage, item, !resume && selected[name] == target[name]); err != nil {
					return empty, err
				}
				continue
			}
			if name == legacyManagerLog && change.Line != "" {
				if err := change.processLog(stream, in, stage, !resume && selected[name] == change.After); err != nil {
					return empty, err
				}
				continue
			}
			if _, write := selected[name]; resume || !write {
				if !item.Mode.IsDir() {
					h := sha256.New()
					if stream.copy(h, in, item.Size, false) != nil || hex.EncodeToString(h.Sum(nil)) != item.Digest {
						return empty, ErrSnapshot
					}
				}
				continue
			}
			path := filepath.Join(stage, name)
			if item.Mode.IsDir() {
				if os.Mkdir(path, 0700) != nil {
					return empty, ErrSnapshot
				}
				continue
			}
			f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err != nil {
				return empty, ErrSnapshot
			}
			ok := stream.copy(f, in, item.Size, false) == nil && f.Chmod(item.Mode.Perm()) == nil && f.Sync() == nil
			if f.Close() != nil || !ok {
				return empty, ErrSnapshot
			}
		}
		var extra [1]byte
		if n, err := in.Read(extra[:]); n != 0 || err != io.EOF {
			return empty, ErrSnapshot
		}
		for i := len(names) - 1; i >= 0; i-- {
			name := names[i]
			if resume || !selected[name].Mode.IsDir() {
				continue
			}
			path := filepath.Join(stage, name)
			if os.Chmod(path, tree[name].Mode.Perm()) != nil || sync104(path) != nil {
				return empty, ErrSnapshot
			}
		}
		got := manualTree{}
		parent, err := os.Open(stage)
		if err != nil {
			return empty, ErrSnapshot
		}
		defer parent.Close()
		entries, err := parent.Readdirnames(3)
		if err != nil && !errors.Is(err, io.EOF) || len(entries) > 2 {
			return empty, ErrSnapshot
		}
		for _, name := range entries {
			if !selected[name].Mode.IsDir() {
				return empty, ErrManualTreeChanged
			}
		}
		left := int64(manualTreeBytes)
		for _, root := range []string{"nikki", "wellboard"} {
			if selected[root].Mode.IsDir() {
				if err := got.visit(parent, root, root, &left); err != nil {
					return empty, err
				}
			}
		}
		if !maps.Equal(selected, got) {
			return empty, ErrSnapshot
		}
		return empty, nil
	}
	if resume {
		_, err = prepare(dest, nil, b)
	} else {
		_, err = stageFiles104(dest, nil, b, prepare)
	}
	return err
}
