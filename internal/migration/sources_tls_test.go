package migration_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/wellboard/wellboard/internal/hwid"
	"github.com/wellboard/wellboard/internal/migration"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
	"github.com/wellboard/wellboard/internal/subscription"
)

func TestStageSources104(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "legacy")
	stage := filepath.Join(root, "stage")
	dest := filepath.Join(stage, "data")
	for _, dir := range []string{src, stage} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	testHWID := "synthetic-hwid-104"
	legacySalt := strings.Repeat("ba", 32)
	pass := []byte("synthetic-stage-pass-104")

	var mu sync.Mutex
	seen := map[string]int{}
	hwids := map[string]string{}
	singleSS := func(name string) string {
		return "proxies:\n  - name: " + name + "\n    type: ss\n    server: 203.0.113.10\n    port: 8388\n    cipher: aes-256-gcm\n    password: \"pass1\"\n    udp: true\n"
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		seen[r.URL.Path]++
		hwids[r.URL.Path] = r.Header.Get("X-Hwid")
		switch r.URL.Path {
		case "/a/mihomo":
			_, _ = w.Write([]byte(singleSS("SS-A-1")))
		case "/b/mihomo":
			_, _ = w.Write([]byte(singleSS("SS-B-1")))
		default:
			t.Errorf("unexpected source path %s", r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	var subs []model.Source
	for i, id := range []string{"sub_a", "sub_b", "sub_c"} {
		subs = append(subs, model.Source{
			ID:                id,
			Kind:              string(model.SourceSubscription),
			Name:              "ABC"[i : i+1],
			URL:               srv.URL + "/" + strings.TrimPrefix(id, "sub_") + "/mihomo",
			Enabled:           id != "sub_c",
			UpdateIntervalSec: 3600,
		})
	}
	state, err := json.Marshal(model.State{Version: store.CurrentVersion, Sources: subs})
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
	inv, err := migration.Backup104(src, archive, pass)
	if err != nil {
		t.Fatal(err)
	}
	if inv != (migration.Inventory104{Subscriptions: 3}) {
		t.Fatalf("backup inventory %+v", inv)
	}
	if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("destination must not exist before staging")
	}
	if _, err := migration.StageSources104(archive, dest, pass); err != nil {
		t.Fatal(err)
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
	if _, err := os.Lstat(filepath.Join(dest, "state.json")); !os.IsNotExist(err) {
		t.Fatal("legacy state copied into staged profile")
	}
	for _, name := range []string{"hwid", "sources.json"} {
		mode(filepath.Join(dest, name), false, 0600)
	}
	saved, err := os.ReadFile(filepath.Join(dest, "hwid"))
	if err != nil || string(saved) != string(identity) {
		t.Fatal("device identity not carried over")
	}

	raw, err := os.ReadFile(filepath.Join(dest, "sources.json"))
	if err != nil {
		t.Fatal(err)
	}
	var profile model.Profile
	if err := json.Unmarshal(raw, &profile); err != nil {
		t.Fatal(err)
	}
	if profile.Validate() != nil {
		t.Fatal("staged profile is not valid")
	}
	byID := map[string]model.Subscription{}
	for _, s := range profile.Subscriptions {
		byID[s.ID] = s
	}
	if len(byID) != 3 || byID["sub_a"].ID == "" || byID["sub_b"].ID == "" || byID["sub_c"].ID == "" {
		t.Fatal("staged profile is missing subscriptions")
	}
	if byID["sub_a"].Name != "A" || byID["sub_b"].Name != "B" || byID["sub_c"].Name != "C" {
		t.Fatal("subscription names not preserved")
	}
	if !byID["sub_a"].Enabled || !byID["sub_b"].Enabled || byID["sub_c"].Enabled {
		t.Fatal("enabled flags not preserved")
	}
	if byID["sub_a"].URLRef == "" || byID["sub_b"].URLRef == "" {
		t.Fatal("subscription URL references missing")
	}

	vault := store.Vault{Root: filepath.Join(dest, "profiles")}
	client := subscription.NewClient("test")
	client.HTTP = srv.Client()
	u := &subscription.Updater{
		Fetcher:     client,
		HWIDManager: hwid.NewManager(dest, true),
		Device:      &subscription.DeviceInfo{OS: "OpenWrt", OSVersion: "25.12", Model: "wb-test"},
	}
	ctx := context.Background()
	var cands []*subscription.Candidate
	var names []string
	serverIDs := map[string]string{}
	for _, id := range []string{"sub_a", "sub_b"} {
		cand, err := u.PrepareSource(ctx, vault, profile, id)
		if err != nil || cand == nil {
			t.Fatalf("source %s: unexpected result", id)
		}
		if cand.State.Sources[0].URL != "" {
			t.Fatal("source URL leaked into candidate")
		}
		if len(cand.State.Servers) != 1 {
			t.Fatalf("source %s: unexpected server count", id)
		}
		s := cand.State.Servers[0]
		if s.SourceID != id || s.Type != "ss" {
			t.Fatalf("source %s: unexpected server attribution", id)
		}
		cands = append(cands, cand)
		names = append(names, s.Name)
		serverIDs[id] = s.ID
	}
	if len(names) != 2 || names[0] == names[1] {
		t.Fatal("server names are not unique across sources")
	}
	if serverIDs["sub_a"] == serverIDs["sub_b"] {
		t.Fatal("server IDs collided across subscriptions")
	}
	if cand, err := u.PrepareSource(ctx, vault, profile, "sub_c"); cand != nil || !errors.Is(err, subscription.ErrSourceUnavailable) {
		t.Fatal("disabled source must not be refreshed")
	}

	payload, err := json.Marshal(cands)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{testHWID, legacySalt, srv.URL, "pass1"} {
		if strings.Contains(string(payload), secret) {
			t.Fatal("private data in candidate JSON")
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 2 || seen["/a/mihomo"] != 1 || seen["/b/mihomo"] != 1 || seen["/c/mihomo"] != 0 {
		t.Fatal("unexpected provider request pattern")
	}
	for path, got := range hwids {
		if got != testHWID {
			t.Errorf("request to %s carried a different device identity", path)
		}
	}
}
