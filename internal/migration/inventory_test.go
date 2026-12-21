package migration_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/migration"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
	"github.com/wellboard/wellboard/internal/subscription"
)

func TestStageInventory104(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "legacy")
	stage := filepath.Join(root, "stage")
	dest := filepath.Join(stage, "data")
	for _, dir := range []string{src, stage} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	testHWID := "synthetic-hwid-inv104"
	legacySalt := strings.Repeat("ca", 32)
	pass := []byte("synthetic-inventory-pass-104")

	ss := func(name string) map[string]any {
		return map[string]any{
			"name": name, "type": "ss",
			"server": "203.0.113.10", "port": 8388,
			"cipher": "aes-256-gcm", "password": "pass1", "udp": true,
		}
	}
	rawA, rawB := ss("SS-A-1"), ss("SS-B-1")
	srvA := subscription.ServerID("sub_a", subscription.Key(rawA))
	srvB := subscription.ServerID("sub_b", subscription.Key(rawB))
	state, err := json.Marshal(model.State{
		Version: store.CurrentVersion,
		Sources: []model.Source{
			{ID: "sub_a", Kind: string(model.SourceSubscription), Name: "A", URL: "https://a.example.invalid/privateA", Enabled: true, UpdateIntervalSec: 3600},
			{ID: "sub_b", Kind: string(model.SourceSubscription), Name: "B", URL: "https://b.example.invalid/privateB", Enabled: true, UpdateIntervalSec: 3600},
		},
		Servers: []model.Server{
			{ID: srvA, SourceID: "sub_a", Name: "SS-A-1", Type: "ss", Raw: rawA},
			{ID: srvB, SourceID: "sub_b", Name: "SS-B-1", Type: "ss", Raw: rawB},
		},
		Groups: []model.Group{
			{ID: "grp_parent", Name: "parent", Type: model.GroupFallback, Members: []string{srvA, "grp_child"}},
			{ID: "grp_child", Name: "child", Type: model.GroupFallback, Members: []string{srvB}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	identity := []byte(testHWID + "\n" + legacySalt + "\n")
	for name, data := range map[string][]byte{"state.json": state, "hwid": identity} {
		if err := os.WriteFile(filepath.Join(src, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}

	archive := filepath.Join(stage, "snapshot.wb")
	if inv, err := migration.Backup104(src, archive, pass); err != nil || inv != (migration.Inventory104{Subscriptions: 2, Servers: 2, Groups: 2}) {
		t.Fatalf("backup inventory %+v err %v", inv, err)
	}
	if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("destination must not exist before staging")
	}
	if inv, err := migration.StageInventory104(archive, dest, pass); err != nil || inv != (migration.Inventory104{Subscriptions: 2, Servers: 2, Groups: 2}) {
		t.Fatal("unexpected inventory report", err)
	}

	mode := func(path string, dir bool, perm os.FileMode) {
		t.Helper()
		st, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if st.IsDir() != dir || st.Mode().Perm() != perm {
			t.Fatalf("%s: dir=%v perm=%v", path, st.IsDir(), st.Mode().Perm())
		}
	}
	mode(dest, true, 0700)
	mode(filepath.Join(dest, "profiles"), true, 0700)
	mode(filepath.Join(dest, "sources"), true, 0700)
	mode(filepath.Join(dest, "inventory.json"), false, 0600)
	mode(filepath.Join(dest, "hwid"), false, 0600)
	savedID, err := os.ReadFile(filepath.Join(dest, "hwid"))
	if err != nil || string(savedID) != string(identity) {
		t.Fatal("device identity not carried over")
	}
	if _, err := os.Lstat(filepath.Join(dest, "baseline.json")); !os.IsNotExist(err) {
		t.Fatal("inventory stage must not publish baseline.json")
	}

	raw, err := os.ReadFile(filepath.Join(dest, "inventory.json"))
	if err != nil {
		t.Fatal(err)
	}
	var profile model.Profile
	if !model.StrictJSON(raw, &profile) || profile.Validate() != nil {
		t.Fatal("inventory.json is not a valid profile")
	}
	subs := map[string]model.Subscription{}
	for _, s := range profile.Subscriptions {
		subs[s.ID] = s
	}
	if len(profile.Subscriptions) != 2 || !subs["sub_a"].Enabled || !subs["sub_b"].Enabled ||
		subs["sub_a"].URLRef == "" || subs["sub_b"].URLRef == "" || subs["sub_a"].URLRef == subs["sub_b"].URLRef {
		t.Fatal("subscription references lost")
	}
	raws := map[string]map[string]any{"sub_a": rawA, "sub_b": rawB}
	names := map[string]string{"sub_a": "SS-A-1", "sub_b": "SS-B-1"}
	bySub := map[string]model.ProfileServer{}
	for _, s := range profile.Servers {
		bySub[s.SubscriptionID] = s
	}
	if len(profile.Servers) != 2 {
		t.Fatal("unexpected server count")
	}
	for id, name := range names {
		s, ok := bySub[id]
		if !ok {
			t.Fatalf("server link to %s missing", id)
		}
		if s.ID != subscription.ServerID(id, subscription.Key(raws[id])) || s.Name != name || s.Type != "ss" || s.Disabled || s.SecretRef == "" {
			t.Fatalf("server %s: wrong ID, name, type, state or secret ref", id)
		}
	}
	if bySub["sub_a"].SecretRef == bySub["sub_b"].SecretRef {
		t.Fatal("secret references are not distinct")
	}
	if len(profile.ServerGroups) != 2 ||
		profile.ServerGroups[0].ID != "grp_parent" || profile.ServerGroups[0].Name != "parent" ||
		profile.ServerGroups[0].Strategy != "fallback" ||
		len(profile.ServerGroups[0].ServerIDs) != 2 ||
		profile.ServerGroups[0].ServerIDs[0] != srvA || profile.ServerGroups[0].ServerIDs[1] != "grp_child" {
		t.Fatal("parent group lost or member order changed")
	}
	if profile.ServerGroups[1].ID != "grp_child" || profile.ServerGroups[1].Name != "child" ||
		profile.ServerGroups[1].Strategy != "fallback" ||
		len(profile.ServerGroups[1].ServerIDs) != 1 || profile.ServerGroups[1].ServerIDs[0] != srvB {
		t.Fatal("child group lost or member order changed")
	}

	vault := store.Vault{Root: filepath.Join(dest, "profiles")}
	for _, sub := range profile.Subscriptions {
		err := vault.WithURL(profile.ID, sub.URLRef, func(value string) error {
			if value != map[string]string{"sub_a": "https://a.example.invalid/privateA", "sub_b": "https://b.example.invalid/privateB"}[sub.ID] {
				t.Fatal("wrong URL mapping")
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, srv := range profile.Servers {
		path := filepath.Join(dest, "sources", "proxies", srv.SecretRef)
		mode(path, false, 0600)
		data, err := os.ReadFile(path)
		var proxy map[string]any
		if err != nil || !model.StrictJSON(data, &proxy) || proxy["name"] != srv.ID || proxy["password"] != "pass1" || proxy["server"] != "203.0.113.10" {
			t.Fatal("wrong private proxy mapping")
		}
	}
	for _, marker := range []string{"https://", "privateA", "privateB", "203.0.113.10", "pass1", "aes-256-gcm", `"raw"`, testHWID, legacySalt, string(pass)} {
		if strings.Contains(string(raw), marker) {
			t.Fatal("profile includes protected value")
		}
	}
}
