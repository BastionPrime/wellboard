package geodata

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/metacubex/mihomo/component/geodata/router"
	"google.golang.org/protobuf/proto"
)

type Snapshot struct {
	IP   string `json:"ip,omitempty"`
	Site string `json:"site,omitempty"`
}

type snapshotData struct {
	ip           map[string]*router.GeoIP
	site         map[string]*router.GeoSite
	ipMatchers   map[string]router.IPMatcher
	siteMatchers map[string]router.DomainMatcher
}

func indexSnapshot(ip, site []byte) (*snapshotData, error) {
	var ips router.GeoIPList
	var sites router.GeoSiteList
	bad := errors.New("invalid geodata snapshot index")
	if proto.Unmarshal(ip, &ips) != nil || proto.Unmarshal(site, &sites) != nil {
		return nil, bad
	}
	s := &snapshotData{
		ip:   make(map[string]*router.GeoIP, len(ips.Entry)),
		site: make(map[string]*router.GeoSite, len(sites.Entry)),
	}
	for _, entry := range ips.Entry {
		key := strings.ToLower(entry.GetCountryCode())
		if key == "" || s.ip[key] != nil {
			return nil, bad
		}
		s.ip[key] = entry
	}
	for _, entry := range sites.Entry {
		key := strings.ToLower(entry.GetCountryCode())
		if key == "" || s.site[key] != nil {
			return nil, bad
		}
		s.site[key] = entry
	}
	return s, nil
}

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
	return BeginPreparedSnapshot(root, pins, nil)
}

// Always reopen and verify both pins, even if the caller already built their index.
func BeginPreparedSnapshot(root string, pins *Snapshot, prepared *PreparedSnapshot) (func(), error) {
	if prepared != nil && (prepared.data == nil || pins == nil || prepared.pins != *pins) {
		return nil, errors.New("geodata snapshot generation changed")
	}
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
		if prepared != nil {
			currentSnapshot.Store(prepared.data)
		} else {
			index, err := indexSnapshot(ip, site)
			if err != nil {
				finish()
				return nil, err
			}
			currentSnapshot.Store(index)
		}
	}
	ClearGeoSiteCache()
	ClearGeoIPCache()
	return finish, nil
}
