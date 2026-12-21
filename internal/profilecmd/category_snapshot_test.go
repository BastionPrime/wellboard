package profilecmd

import (
	"bytes"
	"github.com/metacubex/mihomo/component/geodata/router"
	"github.com/wellboard/wellboard/internal/geodata"
	"github.com/wellboard/wellboard/internal/store"
	"google.golang.org/protobuf/proto"
	"os"
	"path/filepath"
	"testing"
)

func TestCategorySnapshotHistory(t *testing.T) {
	h, _ := fixture(t)
	vault := store.Vault{Root: h.vault}
	path := filepath.Join(h.current, "GeoSite.dat")
	makeRecord := func(tag, host string) *router.GeoSite {
		return &router.GeoSite{CountryCode: tag, Domain: []*router.Domain{{Type: router.Domain_Full, Value: host}}}
	}
	stage := func(host string, rev uint64) store.Snapshot {
		data, err := proto.Marshal(&router.GeoSiteList{Entry: []*router.GeoSite{makeRecord("OTHER", "excluded.test"), makeRecord("MEDIA", host), makeRecord("STATIC", "static.test")}})
		if err != nil {
			t.Fatal(err)
		}
		write(t, path, string(data))
		data, err = readCategoryFile(path)
		if err != nil {
			t.Fatal(err)
		}
		part, err := geodata.Snapshot(data, []string{"static", "media", "MEDIA"})
		if err != nil {
			t.Fatal(err)
		}
		same, err := geodata.Snapshot(data, []string{"Media", "Static"})
		if err != nil || !bytes.Equal(part, same) || bytes.Contains(part, []byte("excluded.test")) {
			t.Fatal("unstable or oversized snapshot")
		}
		if b, e := geodata.Snapshot(data, []string{"media", "absent"}); e == nil || len(b) != 0 {
			t.Fatal("partial result")
		}
		key, err := vault.PinSource(part)
		if err != nil {
			t.Fatal(err)
		}
		profile := []byte(`{"id":"lab"}`)
		snap := store.Snapshot{Revision: rev, Digest: store.Digest(profile), Sources: map[string]string{"@geosite": key}}
		if err = vault.Stage(snap, profile, nil, nil); err != nil {
			t.Fatal(err)
		}
		return snap
	}
	old := stage("old.test", 1)
	next := stage("new.test", 2)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	history := []store.Snapshot{next, old}
	if err := vault.Collect(history); err != nil {
		t.Fatal(err)
	}
	if err := vault.Check(history); err != nil {
		t.Fatal(err)
	}
	for i, s := range history {
		b, err := readCategoryFile(filepath.Join(h.vault, s.Sources["@geosite"]))
		if err != nil {
			t.Fatal(err)
		}
		m, err := geodata.SiteMatcher(b, "media")
		if err != nil || m.ApplyDomain("old.test") != (i == 1) || m.ApplyDomain("new.test") != (i == 0) {
			t.Fatal("wrong generation", i, err)
		}
	}
	write(t, filepath.Join(h.vault, old.Sources["@geosite"]), "broken")
	if vault.Check(history) == nil {
		t.Fatal("corruption not detected")
	}
}
