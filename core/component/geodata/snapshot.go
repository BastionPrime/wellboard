package geodata

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
)

type Snapshot struct {
	IP   string `json:"ip,omitempty"`
	Site string `json:"site,omitempty"`
}

type snapshotData struct{ ip, site []byte }

var parsing sync.Mutex
var currentSnapshot atomic.Pointer[snapshotData]

func readSnapshot(root, key string) ([]byte, error) {
	if key == "" {
		return nil, nil
	}
	bad := errors.New("invalid geodata snapshot")
	if len(key) != 64 {
		return nil, bad
	}
	if _, err := hex.DecodeString(key); err != nil {
		return nil, bad
	}
	path := filepath.Join(root, key)
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() < 1 || st.Size() > 80<<20 {
		return nil, bad
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(st, opened) {
		return nil, bad
	}
	data := make([]byte, st.Size())
	if _, err = io.ReadFull(f, data); err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != key {
		return nil, bad
	}
	if _, err = f.Read(make([]byte, 1)); err != io.EOF {
		return nil, bad
	}
	return data, nil
}

// Serialize parsing, not traffic. The compiled rules retain the matchers.
func BeginSnapshot(root string, pins *Snapshot) (func(), error) {
	parsing.Lock()
	finish := func() { currentSnapshot.Store(nil); ClearGeoSiteCache(); ClearGeoIPCache(); parsing.Unlock() }
	if pins != nil {
		ip, err := readSnapshot(root, pins.IP)
		if err != nil {
			finish()
			return nil, err
		}
		site, err := readSnapshot(root, pins.Site)
		if err != nil {
			finish()
			return nil, err
		}
		currentSnapshot.Store(&snapshotData{ip, site})
	}
	ClearGeoSiteCache()
	ClearGeoIPCache()
	return finish, nil
}
