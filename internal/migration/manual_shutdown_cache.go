package migration

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"runtime/debug"

	bolt "github.com/metacubex/bbolt"
	"github.com/wellboard/wellboard/internal/store"
	"golang.org/x/sys/unix"
	"gopkg.in/yaml.v3"
)

const (
	shutdownCachePath = "nikki/run/cache.db"
	cacheBlock        = 512
	cacheRecord       = cacheBlock + 2
	cachePatchLimit   = 64 * cacheRecord
)

func (s manualShutdown) hasCache() bool {
	return s.CacheFrom != "" || s.CacheTo != "" || s.CachePatch != ""
}

func (s manualShutdown) validCache() bool {
	return validReceiptHash(s.CacheFrom) && validReceiptHash(s.CacheTo) && s.CacheFrom != s.CacheTo &&
		len(s.CachePatch) > 0 && len(s.CachePatch) <= base64.StdEncoding.EncodedLen(cachePatchLimit)
}

func (s manualShutdown) cacheTarget(before manualTreeEntry) (manualTreeEntry, bool) {
	if !s.validCache() || before.Digest != s.CacheFrom || (before.Mode != 0600 && before.Mode != 0644) ||
		before.Size <= 0 || before.Size > manualSelectorCacheMax || before.Size%cacheBlock != 0 {
		return manualTreeEntry{}, false
	}
	before.Digest = s.CacheTo
	return before, true
}

func replayShutdownOffset(original []byte) []byte {
	return replayShutdownCursor(original, netip.Prefix{})
}

func replayShutdownCursor(original []byte, advance netip.Prefix) []byte {
	return replayShutdownPosition(original, advance, netip.Addr{})
}

// Derive the write solely from sealed archives. Never take the next address
// or any other row from the database presented by the stopped service.
func replayShutdownPosition(original []byte, advance netip.Prefix, reused netip.Addr) (result []byte) {
	previous := debug.SetPanicOnFault(true)
	defer debug.SetPanicOnFault(previous)
	defer func() {
		if recover() != nil {
			clear(result)
			result = nil
		}
	}()
	if len(original) < 8192 || len(original) > manualSelectorCacheMax || len(original)%cacheBlock != 0 {
		return nil
	}
	mem, err := unix.MemfdCreate("wb-offset", unix.MFD_CLOEXEC)
	if err != nil {
		return nil
	}
	f := os.NewFile(uintptr(mem), "wb-offset")
	defer f.Close()
	if n, err := f.Write(original); err != nil || n != len(original) {
		return nil
	}
	fd, err := unix.FcntlInt(f.Fd(), unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		return nil
	}
	dup := os.NewFile(uintptr(fd), f.Name())
	defer dup.Close()
	db, err := bolt.Open(f.Name(), 0600, &bolt.Options{
		OpenFile:     func(_ string, _ int, _ os.FileMode) (*os.File, error) { return dup, nil },
		MaxSize:      manualSelectorCacheMax,
		Timeout:      manualSelectorCacheWait,
		NoStatistics: true,
	})
	if err != nil {
		return nil
	}
	defer func() {
		if db != nil {
			db.Close()
		}
	}()
	err = db.Update(func(tx *bolt.Tx) error {
		pool := tx.Bucket([]byte("fakeip"))
		choices := tx.Bucket([]byte("selected"))
		if pool == nil || choices == nil || tx.Size() <= 0 || tx.Size() > int64(len(original)) {
			return ErrManualCacheChanged
		}
		// A cleared Fallback may sort before the menu pointing to it. Require
		// an actual saved choice and never write to selected during replay.
		cursor := choices.Cursor()
		for k, v := cursor.First(); ; k, v = cursor.Next() {
			if len(k) == 0 || v == nil {
				return ErrManualCacheChanged
			}
			if len(v) != 0 {
				break
			}
		}
		key := []byte("key-offset-fake-ip")
		ip, ok := netip.AddrFromSlice(pool.Get(key))
		if !ok || !ip.Is4() || ip.IsUnspecified() || ip.IsMulticast() {
			return ErrManualCacheChanged
		}
		if advance.IsValid() {
			end, ok := shutdownPoolEnd(pool, advance, ip)
			if !ok {
				return ErrManualCacheChanged
			}
			if reused.IsValid() {
				if !advance.Contains(reused) || !ip.Less(reused) || end.Less(reused) {
					return ErrManualCacheChanged
				}
				ip = reused
			} else {
				ip = end
			}
		} else if reused.IsValid() {
			return ErrManualCacheChanged
		}
		return pool.Put(key, ip.AsSlice())
	})
	closeErr := db.Close()
	db = nil
	if closeErr != nil || err != nil {
		return nil
	}
	info, err := f.Stat()
	if err != nil || info.Size() != int64(len(original)) {
		return nil
	}
	out := make([]byte, len(original))
	if _, err := f.ReadAt(out, 0); err != nil {
		clear(out)
		return nil
	}
	return out
}

type shutdownCacheConfig struct {
	Profile struct {
		Persist bool `yaml:"store-fake-ip"`
	} `yaml:"profile"`
	DNS struct {
		Enable bool   `yaml:"enable"`
		Mode   string `yaml:"enhanced-mode"`
		Range  string `yaml:"fake-ip-range"`
	} `yaml:"dns"`
}

func shutdownConfig(raw []byte) (shutdownCacheConfig, bool) {
	var cfg shutdownCacheConfig
	cfg.DNS.Range = "198.18.0.1/16"
	d := yaml.NewDecoder(bytes.NewReader(raw))
	ok := d.Decode(&cfg) == nil && cfg.Profile.Persist && d.Decode(new(yaml.Node)) == io.EOF
	return cfg, ok
}

func (cfg shutdownCacheConfig) network() (netip.Prefix, bool) {
	prefix, err := netip.ParsePrefix(cfg.DNS.Range)
	return prefix, err == nil && cfg.DNS.Enable && cfg.DNS.Mode == "fake-ip" && prefix.Addr().Is4()
}

func captureShutdownCache(dest, etc string, saved, live manualTree, s *manualShutdown, history *shutdownHistory) bool {
	before, after := saved[shutdownCachePath], live[shutdownCachePath]
	if s == nil || s.hasCache() || !s.validAppend() || before.Size != after.Size || before.Size%cacheBlock != 0 ||
		before.Mode != after.Mode || before.Digest == after.Digest || !validReceiptHash(after.Digest) {
		return false
	}
	const config = "nikki/run/config.yaml"
	raw, err := stopRuntimeFile(dest, config, saved[config], 8<<20)
	if err != nil {
		return false
	}
	defer clear(raw)
	cfg, ok := shutdownConfig(raw)
	if !ok {
		return false
	}
	original, err := stopRuntimeFile(dest, shutdownCachePath, before, manualSelectorCacheMax)
	if err != nil {
		return false
	}
	defer clear(original)
	var replay []byte
	if history != nil && history.position.IsValid() {
		prefix, ok := cfg.network()
		if !ok || history.cache != before || history.config != saved[config] || !history.valid() {
			return false
		}
		replay = replayShutdownPosition(original, prefix, history.position)
	} else {
		replay = replayShutdownOffset(original)
		if len(replay) != len(original) {
			clear(replay)
			return false
		}
		if store.Digest(replay) != after.Digest {
			clear(replay)
			prefix, ok := cfg.network()
			if !ok {
				return false
			}
			replay = replayShutdownCursor(original, prefix)
		}
	}
	defer clear(replay)
	if len(replay) != len(original) || store.Digest(replay) != after.Digest {
		return false
	}
	current, err := stopRuntimeFile(etc, shutdownCachePath, after, manualSelectorCacheMax)
	if err != nil {
		return false
	}
	defer clear(current)
	if !bytes.Equal(current, replay) {
		return false
	}
	// Keep the exact changed blocks inside the existing sealed record. Restoring
	// must not depend on bbolt's allocator, page size or a future library version.
	patch := make([]byte, 0, cachePatchLimit)
	defer clear(patch[:cap(patch)])
	for i := 0; i < len(original); i += cacheBlock {
		if bytes.Equal(original[i:i+cacheBlock], replay[i:i+cacheBlock]) {
			continue
		}
		if len(patch)+cacheRecord > cachePatchLimit {
			return false
		}
		patch = binary.BigEndian.AppendUint16(patch, uint16(i/cacheBlock))
		patch = append(patch, replay[i:i+cacheBlock]...)
	}
	s.CacheFrom, s.CacheTo = before.Digest, after.Digest
	s.CachePatch = base64.StdEncoding.EncodeToString(patch)
	return s.validCache()
}

func (s manualShutdown) applyCachePatch(data []byte) bool {
	if !s.validCache() || len(data) == 0 || len(data) > manualSelectorCacheMax || len(data)%cacheBlock != 0 || store.Digest(data) != s.CacheFrom {
		return false
	}
	patch, err := base64.StdEncoding.Strict().DecodeString(s.CachePatch)
	defer clear(patch)
	if err != nil || len(patch) == 0 || len(patch) > cachePatchLimit || len(patch)%cacheRecord != 0 || base64.StdEncoding.EncodeToString(patch) != s.CachePatch {
		return false
	}
	end := 0
	for len(patch) > 0 {
		off := int(binary.BigEndian.Uint16(patch)) * cacheBlock
		if off < end || off+cacheBlock > len(data) || bytes.Equal(data[off:off+cacheBlock], patch[2:cacheRecord]) {
			return false
		}
		end = off + cacheBlock
		copy(data[off:end], patch[2:cacheRecord])
		patch = patch[cacheRecord:]
	}
	return store.Digest(data) == s.CacheTo
}

func (s manualShutdown) processCache(stream *treeStream, in io.Reader, stage string, before manualTreeEntry, extract bool) error {
	after, ok := s.cacheTarget(before)
	if !ok {
		return ErrSnapshot
	}
	out := bytes.NewBuffer(make([]byte, 0, before.Size))
	defer func() { clear(out.Bytes()) }()
	if stream.copy(out, in, before.Size, false) != nil || !s.applyCachePatch(out.Bytes()) {
		return ErrSnapshot
	}
	if !extract {
		return nil
	}
	f, err := os.OpenFile(filepath.Join(stage, shutdownCachePath), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return ErrSnapshot
	}
	n, err := f.Write(out.Bytes())
	written := err == nil && int64(n) == after.Size && f.Chmod(after.Mode) == nil && f.Sync() == nil
	if f.Close() != nil || !written {
		return ErrSnapshot
	}
	return nil
}
