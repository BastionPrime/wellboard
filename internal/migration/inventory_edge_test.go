package migration

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/model"
)

func offline104(t *testing.T, st model.State) (string, error) {
	t.Helper()
	stage := t.TempDir()
	if err := os.Chmod(stage, 0700); err != nil {
		t.Fatal(err)
	}
	st.Version = 3
	raw, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	_, err = prepareProfile104(stage, map[string][]byte{"state.json": raw, "hwid": []byte("fixture-hwid-104\n" + strings.Repeat("ba", 32) + "\n")}, withInventory104)
	return stage, err
}

func offlineServer104(id, src string) model.Server {
	return model.Server{ID: id, SourceID: src, Name: "Twin", Type: "ss", Raw: map[string]any{"name": "Twin", "type": "ss", "server": "192.0.2.1", "port": "443", "cipher": "aes-128-gcm", "password": "private-fixture"}}
}

func TestInventory104Availability(t *testing.T) {
	st := model.State{Sources: []model.Source{
		{ID: "manual", Kind: "manual"},
		{ID: "off", Name: "Off", Kind: "subscription", URL: "https://off.example.invalid/feed"},
		{ID: "expired", Name: "Expired", Kind: "subscription", URL: "https://expired.example.invalid/feed", Enabled: true, UserInfo: &model.UserInfo{Expire: 1}},
		{ID: "active", Name: "Active", Kind: "subscription", URL: "https://active.example.invalid/feed", Enabled: true},
	}, Servers: []model.Server{offlineServer104("a", "manual"), offlineServer104("b", "off"), offlineServer104("c", "expired"), offlineServer104("d", "active"), offlineServer104("e", "active")}}
	st.Servers[3].Stale = true
	st.Servers[4].Disabled = true
	for i, typ := range []model.GroupType{model.GroupSelect, model.GroupLoadBalance, model.GroupURLTest} {
		st.Groups = append(st.Groups, model.Group{ID: []string{"g1", "g2", "g3"}[i], Name: "Pool", Type: typ, Members: []string{"a", "b", "c", "d", "e"}})
	}
	dir, err := offline104(t, st)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "inventory.json"))
	if err != nil {
		t.Fatal(err)
	}
	var p model.Profile
	if !model.StrictJSON(raw, &p) || p.Validate() != nil || p.Standalone() || len(p.Servers) != 5 || len(p.ServerGroups) != 3 {
		t.Fatal("profile safety")
	}
	for i, g := range p.ServerGroups {
		if g.Strategy != string(st.Groups[i].Type) {
			t.Fatal("strategy replaced")
		}
	}
	for i, s := range p.Servers {
		missing := i == 2 || i == 3
		if s.Disabled != (i == 4) || s.Missing != missing || (s.SecretRef == "") != missing || (s.SubscriptionID == "") != (i == 0) {
			t.Fatalf("availability %d", i)
		}
	}
	files, err := os.ReadDir(filepath.Join(dir, "sources", "proxies"))
	if err != nil || len(files) != 3 {
		t.Fatal("unexpected closed file count")
	}
}

func TestInventory104RejectsAmbiguousInput(t *testing.T) {
	for name, change := range map[string]func(*model.State){
		"orphan":           func(s *model.State) { s.Servers[0].SourceID = "none" },
		"duplicate bucket": func(s *model.State) { s.Sources = append(s.Sources, s.Sources[0]) },
		"duplicate server": func(s *model.State) { s.Servers = append(s.Servers, s.Servers[0]) },
		"stale manual":     func(s *model.State) { s.Servers[0].Stale = true },
		"pinned":           func(s *model.State) { s.Servers[0].Pinned = true },
		"unsafe option":    func(s *model.State) { s.Servers[0].Raw["routing-mark"] = 1 },
		"port":             func(s *model.State) { s.Servers[0].Raw["port"] = 65536 },
		"type":             func(s *model.State) { s.Servers[0].Raw["type"] = "trojan" },
		"reserved":         func(s *model.State) { s.Servers[0].ID = "direct"; s.Groups[0].Members = []string{"direct"} },
		"secret":           func(s *model.State) { s.Groups[0].Name = "fixture-hwid-104" },
		"url":              func(s *model.State) { s.Servers[0].Name = "https://hidden.invalid/" },
		"cycle":            func(s *model.State) { s.Groups[0].Members = []string{"g"} },
		"unknown member":   func(s *model.State) { s.Groups[0].Members = []string{"absent"} },
		"unknown strategy": func(s *model.State) { s.Groups[0].Type = "new" },
	} {
		t.Run(name, func(t *testing.T) {
			st := model.State{Sources: []model.Source{{ID: "manual", Kind: "manual"}}, Servers: []model.Server{offlineServer104("a", "manual")}, Groups: []model.Group{{ID: "g", Name: "G", Type: model.GroupFallback, Members: []string{"a"}}}}
			change(&st)
			dir, err := offline104(t, st)
			if err != ErrSnapshot {
				t.Fatal("did not reject")
			}
			if _, err := os.Stat(filepath.Join(dir, "inventory.json")); !os.IsNotExist(err) {
				t.Fatal("invalid candidate written")
			}
		})
	}
}
