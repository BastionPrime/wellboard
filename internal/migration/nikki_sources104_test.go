package migration

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/nikki"
	"github.com/wellboard/wellboard/internal/store"
	"github.com/wellboard/wellboard/internal/subscription"
)

func TestNikkiSources104(t *testing.T) {
	const a = "https://a.example.invalid/feed"
	const b = "https://b.example.invalid/feed"
	root := t.TempDir()
	path := filepath.Join(root, "nikki")
	if err := os.WriteFile(path, []byte("config subscription"), 0600); err != nil {
		t.Fatal(err)
	}
	read := func(context.Context) ([]nikki.SubscriptionEntry, error) {
		return []nikki.SubscriptionEntry{{URL: b, Name: "Резерв"}, {URL: a, Name: "Основной"}, {URL: b, Name: "Дубль"}}, nil
	}
	n, err := readNikkiSources104(path, read)
	if err != nil || len(n.urls) != 2 {
		t.Fatal("wrong source count", err)
	}
	files := map[string][]byte{"state.json": []byte(`{"version":3,"sources":[{"id":"first","kind":"subscription","name":"Original","enabled":false,"url":"` + a + `"}]}`), "hwid": []byte("synthetic-hwid-104\n" + strings.Repeat("ba", 32) + "\n")}
	original := bytes.Clone(files["state.json"])
	stage := t.TempDir()
	if err := os.Chmod(stage, 0700); err != nil {
		t.Fatal(err)
	}
	report, err := writeProfile104(stage, files, onlySources104, nil, &n)
	if err != nil || report.Subscriptions != 2 || !bytes.Equal(original, files["state.json"]) {
		t.Fatal("source merge", err)
	}
	raw, err := os.ReadFile(filepath.Join(stage, "sources.json"))
	var profile model.Profile
	if err != nil || bytes.Contains(raw, []byte("example.invalid")) || json.Unmarshal(raw, &profile) != nil || len(profile.Subscriptions) != 2 {
		t.Fatal("bad or unsafe profile")
	}
	first, second := profile.Subscriptions[0], profile.Subscriptions[1]
	if first.Enabled || first.ID != "first" || first.Name != "Original" || second.Name != "Резерв" || !second.Enabled || first.URLRef == second.URLRef {
		t.Fatal("subscription attributes changed")
	}
	vault := store.Vault{Root: filepath.Join(stage, "profiles")}
	for i, u := range []string{a, b} {
		if err := vault.WithURL(profile.ID, profile.Subscriptions[i].URLRef, func(got string) error {
			if got != u {
				return ErrSnapshot
			}
			return nil
		}); err != nil {
			t.Fatal("wrong vault mapping")
		}
	}
	fresh := t.TempDir()
	if err := os.Chmod(fresh, 0700); err != nil {
		t.Fatal(err)
	}
	blank := map[string][]byte{"state.json": []byte(`{"version":3,"sources":[],"servers":[]}`), "hwid": files["hwid"]}
	if _, err := writeProfile104(fresh, blank, onlySources104, nil, &n); err != nil {
		t.Fatal(err)
	}
	freshJSON, err := os.ReadFile(filepath.Join(fresh, "sources.json"))
	var imported model.Profile
	if err != nil || !model.StrictJSON(freshJSON, &imported) || len(imported.Subscriptions) != 2 || imported.Subscriptions[0].Name != "Резерв" || imported.Subscriptions[1].Name != "Основной" || bytes.Contains(freshJSON, []byte("example.invalid")) {
		t.Fatal("name or order changed")
	}
	freshVault := store.Vault{Root: filepath.Join(fresh, "profiles")}
	for i, want := range []string{b, a} {
		if err := freshVault.WithURL(imported.ID, imported.Subscriptions[i].URLRef, func(got string) error {
			if got != want {
				return ErrSnapshot
			}
			return nil
		}); err != nil {
			t.Fatal("name mapped to wrong URL")
		}
	}
	for _, mode := range []string{"partial", "unsafe", "changed", "missing"} {
		t.Run(mode, func(t *testing.T) {
			if mode == "missing" {
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			}
			got, err := readNikkiSources104(path, func(context.Context) ([]nikki.SubscriptionEntry, error) {
				switch mode {
				case "partial":
					return []nikki.SubscriptionEntry{{URL: a}}, errors.New("unreadable")
				case "unsafe":
					return []nikki.SubscriptionEntry{{URL: a}, {URL: "http://not-https.invalid/sub"}}, nil
				case "changed":
					if err := os.WriteFile(path, []byte("new config"), 0600); err != nil {
						t.Fatal(err)
					}
				}
				return []nikki.SubscriptionEntry{{URL: b}}, nil
			})
			if !errors.Is(err, ErrNikkiSources104) || len(got.urls) != 0 {
				t.Fatal("partial or stale import allowed")
			}
		})
	}
}

func TestNikkiSources104MergeWithIDs(t *testing.T) {
	const firstURL = "https://example.invalid/feed"
	const secondURL = "https://example.invalid/abcd"
	firstID, secondID := strings.Repeat("1", 32), strings.Repeat("2", 32)
	candidates := []string{
		strings.Repeat("0", 14) + "abcd" + strings.Repeat("0", 14),
		strings.Repeat("0", 14) + "feed" + strings.Repeat("0", 14),
		firstID,
		secondID,
	}
	n := NikkiSources104{urls: []string{firstURL, secondURL}}
	var old Staged
	calls := 0
	if err := n.mergeWithIDs(&old, func() string {
		if calls >= len(candidates) {
			t.Fatal("requested an unexpected ID")
		}
		id := candidates[calls]
		calls++
		return id
	}); err != nil {
		t.Fatal(err)
	}
	if calls != len(candidates) || len(old.State.Sources) != 2 {
		t.Fatalf("got %d ID attempts and %d sources; want 4 attempts and 2 sources", calls, len(old.State.Sources))
	}
	for i, want := range []struct{ id, url string }{{firstID, firstURL}, {secondID, secondURL}} {
		if got := old.State.Sources[i]; got.ID != want.id || got.URL != want.url {
			t.Fatalf("source %d: got ID %q and URL %q; want %q and %q", i, got.ID, got.URL, want.id, want.url)
		}
	}
}

func TestNikkiSources104MergeWithIDsExhausted(t *testing.T) {
	n := NikkiSources104{urls: []string{"https://example.invalid/feed"}}
	var old Staged
	calls := 0
	err := n.mergeWithIDs(&old, func() string {
		calls++
		if calls > 16 {
			t.Fatal("exceeded 16 attempts to generate a safe ID")
		}
		return strings.Repeat("0", 14) + "feed" + strings.Repeat("0", 14)
	})
	if !errors.Is(err, ErrNikkiSources104) || calls == 0 || len(old.State.Sources) != 0 {
		t.Fatalf("got error %v, %d ID attempts and %d sources; want ErrNikkiSources104, 1–16 attempts and no sources", err, calls, len(old.State.Sources))
	}
}

func TestNikkiFetch104(t *testing.T) {
	const hw = "synthetic-hwid-104"
	const node = "  - {name: Duplicate, type: ss, server: 203.0.113.2, port: 18445, cipher: aes-128-gcm, password: "
	var hits, goodHits, conflictHits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-hwid") != hw || r.Method != "GET" {
			t.Error("wrong identity")
			w.WriteHeader(403)
			return
		}
		hits.Add(1)
		switch r.URL.Path {
		case "/second/mihomo":
			goodHits.Add(1)
			w.Header().Set("profile-update-interval", "6")
			_, _ = w.Write([]byte("proxies:\n  - name: SecondServer\n    type: ss\n    server: 203.0.113.2\n    port: 18444\n    cipher: aes-128-gcm\n    password: synthetic137\n"))
		case "/conflict/mihomo":
			conflictHits.Add(1)
			_, _ = w.Write([]byte("proxies:\n" + node + "synthetic-first}\n" + node + "synthetic-other}\n"))
		case "/identical/mihomo":
			_, _ = w.Write([]byte("proxies:\n" + strings.Repeat(node+"synthetic-first}\n", 2)))
		case "/refuse/mihomo":
			w.Header().Set("x-hwid-limit", "true")
			w.WriteHeader(403)
		case "/empty/mihomo":
			_, _ = w.Write([]byte("proxies: []\n"))
		default:
			t.Error("unexpected request")
			w.WriteHeader(403)
		}
	}))
	defer srv.Close()
	client := subscription.NewClient("test")
	client.HTTP = srv.Client()
	files := map[string][]byte{"state.json": []byte(`{"version":3,"sources":[{"id":"first","kind":"subscription","name":"Original","enabled":true,"url":"` + srv.URL + `/first"}]}`), "hwid": []byte(hw + "\n" + strings.Repeat("ba", 32) + "\n")}
	old, err := Import104(files["state.json"], files["hwid"], nil)
	if err != nil {
		t.Fatal(err)
	}
	feeds := NikkiSources104{urls: []string{srv.URL + "/first", srv.URL + "/second"}}
	if err = feeds.loadNew(context.Background(), old, client); err != nil || hits.Load() != 1 {
		t.Fatal("download", err)
	}
	stage := t.TempDir()
	if os.Chmod(stage, 0700) != nil {
		t.Fatal("stage")
	}
	report, err := writeProfile104(stage, files, withInventory104, nil, &feeds)
	if err != nil || report.Subscriptions != 2 || report.Servers != 1 || len(old.State.Servers) != 0 || len(old.State.Sources) != 1 {
		t.Fatal("inventory", err)
	}
	raw, err := os.ReadFile(filepath.Join(stage, "inventory.json"))
	var profile model.Profile
	if err != nil || bytes.Contains(raw, []byte(srv.URL)) || bytes.Contains(raw, []byte("synthetic137")) || !model.StrictJSON(raw, &profile) || profile.Validate() != nil {
		t.Fatal("invalid inventory")
	}
	if profile.Servers[0].SubscriptionID != profile.Subscriptions[1].ID || profile.Servers[0].SecretRef == "" || profile.Subscriptions[1].AutoMinutes != 360 {
		t.Fatal("lost server or provider settings")
	}
	for _, tc := range []struct {
		name      string
		afterGood bool
	}{
		{name: "conflicting_duplicate"},
		{name: "conflict_after_success", afterGood: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			goodHits.Store(0)
			conflictHits.Store(0)
			var urls []string
			if tc.afterGood {
				urls = append(urls, srv.URL+"/second")
			}
			urls = append(urls, srv.URL+"/conflict")
			rejected := NikkiSources104{urls: urls}
			err := rejected.loadNew(context.Background(), old, client)
			if conflictHits.Load() != 1 || (goodHits.Load() == 1) != tc.afterGood {
				t.Fatal("expected feeds were not fetched in the TLS fixture")
			}
			if !errors.Is(err, ErrNikkiFetch104) || rejected.loaded != nil {
				t.Errorf("wanted ErrNikkiFetch104 and nil loaded: expected error=%t, loaded nil=%t", errors.Is(err, ErrNikkiFetch104), rejected.loaded == nil)
			}
		})
	}
	t.Run("identical_duplicate", func(t *testing.T) {
		url := srv.URL + "/identical"
		identical := NikkiSources104{urls: []string{url}}
		if err := identical.loadNew(context.Background(), old, client); err != nil {
			t.Fatal("identical duplicate was rejected")
		}
		if len(identical.loaded) != 1 || len(identical.loaded[url].servers) != 1 {
			t.Fatal("identical duplicates must collapse to one node")
		}
	})
	for _, path := range []string{"refuse", "empty"} {
		rejected := NikkiSources104{urls: []string{srv.URL + "/second", srv.URL + "/" + path}}
		if err := rejected.loadNew(context.Background(), old, client); !errors.Is(err, ErrNikkiFetch104) || rejected.loaded != nil {
			t.Fatal("partial result accepted")
		}
	}
}

func TestNikkiLoadedIDConflict(t *testing.T) {
	const first = "https://one.invalid/feed"
	const second = "https://two.invalid/abcd"
	for _, id := range []string{strings.Repeat("1", 32), strings.Repeat("0", 28) + "feed"} {
		n := NikkiSources104{urls: []string{first, second}, loaded: map[string]loadedFeed104{}}
		for i, url := range n.urls {
			source := model.Source{ID: []string{strings.Repeat("1", 32), id}[i], Kind: string(model.SourceSubscription), URL: url}
			n.loaded[url] = loadedFeed104{source: source, servers: []model.Server{{SourceID: source.ID}}}
		}
		var old Staged
		if err := n.merge(&old); !errors.Is(err, ErrNikkiSources104) || len(old.State.Sources) != 0 || len(old.State.Servers) != 0 {
			t.Fatal("accepted conflicting loaded ID or partially merged sources")
		}
	}
}
