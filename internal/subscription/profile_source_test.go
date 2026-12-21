package subscription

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
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
)

func TestPrepareSourceTLS(t *testing.T) {
	root := t.TempDir()
	v := store.Vault{Root: filepath.Join(root, "profiles")}
	var mu sync.Mutex
	seen := map[string]int{}
	var identity string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.TLS == nil || r.Method != "GET" || r.URL.RawQuery != "fixture=wb45" {
			t.Error("unexpected request format")
		}
		for k, want := range map[string]string{"User-Agent": "WellBoard/1.0.4 mihomo", "X-Device-OS": "OpenWrt", "X-Ver-OS": "25.12", "X-Device-Model": "wb-test"} {
			if r.Header.Get(k) != want {
				t.Error("missing or changed header", k)
			}
		}
		got := r.Header.Get("X-Hwid")
		if !hwid.ValidPattern.MatchString(got) || len(got) != hwid.HWIDLen {
			t.Error("missing device identity")
		}
		if identity == "" {
			identity = got
		} else if identity != got {
			t.Error("identity changed across sources or restart")
		}
		seen[r.URL.Path]++
		switch r.URL.Path {
		case "/a/mihomo":
			w.Header().Set("x-hwid-active", "true")
		case "/b/mihomo":
			switch seen[r.URL.Path] {
			case 2:
				w.Header().Set("x-hwid-max-devices-reached", "true")
			case 3:
				w.Header().Set("x-hwid-not-supported", "true")
			case 4:
				w.WriteHeader(http.StatusForbidden)
				return
			}
		default:
			t.Error("unexpected source")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(yamlBody))
	}))
	defer srv.Close()
	d, err := v.BeginURLs("profile")
	if err != nil {
		t.Fatal(err)
	}
	var subs []model.Subscription
	for _, id := range []string{"a", "b", "disabled", "insecure"} {
		raw := srv.URL + "/" + id + "/mihomo?fixture=wb45"
		if id == "insecure" {
			raw = strings.Replace(raw, "https://", "http://", 1)
		}
		ref, err := d.Put(raw)
		if err != nil {
			t.Fatal(err)
		}
		subs = append(subs, model.Subscription{ID: id, Name: id, URLRef: ref, Enabled: id != "disabled"})
	}
	if err = d.Commit(); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(model.Profile{SchemaVersion: 1, ID: "profile", Revision: 1, Subscriptions: subs, DefaultAction: model.RouteAction{Kind: "DIRECT"}})
	var profile model.Profile
	if err != nil || json.Unmarshal(raw, &profile) != nil || profile.Validate() != nil {
		t.Fatal("bad profile fixture")
	}
	updater := func(mac string) *Updater {
		h := hwid.NewManager(root, true)
		h.MAC = mac
		c := NewClient("1.0.4")
		c.HTTP = srv.Client()
		return &Updater{Fetcher: c, HWIDManager: h, Device: &DeviceInfo{OS: "OpenWrt", OSVersion: "25.12", Model: "wb-test"}}
	}
	ctx := context.Background()
	u := updater("02:00:00:00:00:01")
	for _, id := range []string{"disabled", "insecure", "unknown"} {
		if c, e := u.PrepareSource(ctx, v, profile, id); c != nil || !errors.Is(e, ErrSourceUnavailable) {
			t.Fatal("accepted invalid source")
		}
	}
	if _, err := os.Stat(u.HWIDManager.Path()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("identity created without a valid source")
	}
	results := make([]*Candidate, 2)
	var wg sync.WaitGroup
	for i, id := range []string{"a", "b"} {
		wg.Add(1)
		go func(i int, id string) {
			defer wg.Done()
			c, e := u.PrepareSource(ctx, v, profile, id)
			if e != nil || c == nil || len(c.State.Servers) != 2 || c.Result.Servers[id] != 2 || c.State.Sources[0].URL != "" {
				t.Error("candidate missing or contains URL")
				return
			}
			for _, s := range c.State.Servers {
				if s.SourceID != id {
					t.Error("cross-source contamination")
				}
			}
			results[i] = c
		}(i, id)
	}
	wg.Wait()
	if t.Failed() {
		return
	}
	if results[0].State.Servers[0].ID == results[1].State.Servers[0].ID {
		t.Fatal("server IDs collided across subscriptions")
	}
	stored, err := u.HWIDManager.Load()
	if err != nil || identity != stored.HWID {
		t.Fatal("saved HWID differs from requests")
	}
	for _, c := range results {
		out, e := json.Marshal(c)
		if e != nil {
			t.Fatal(e)
		}
		for _, secret := range []string{identity, stored.Salt, "wb45", srv.URL, "pass1"} {
			if strings.Contains(string(out), secret) {
				t.Fatal("private data in candidate JSON")
			}
		}
	}
	u = updater("02:00:00:00:00:02")
	for _, want := range []error{ErrHWIDLimit, ErrHWIDNotSupported, ErrForbidden} {
		c, e := u.PrepareSource(ctx, v, profile, "b")
		if c != nil || !errors.Is(e, want) {
			t.Fatal("provider rejection produced an incorrect result")
		}
	}
	again, err := u.PrepareSource(ctx, v, profile, "a")
	if err != nil || again.State.Servers[0].ID != results[0].State.Servers[0].ID {
		t.Fatal("unaffected source lost after restart")
	}
	after, _ := json.Marshal(profile)
	if string(raw) != string(after) {
		t.Fatal("changed active profile")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 2 || seen["/a/mihomo"] != 2 || seen["/b/mihomo"] != 4 {
		t.Fatal("unexpected number of provider requests")
	}
}

func TestExplicitHWIDRefusal(t *testing.T) {
	for _, tc := range []struct {
		header string
		status int
		want   error
	}{
		{"x-hwid-limit", 404, ErrHWIDLimit},
		{"x-hwid-max-devices-reached", 404, ErrHWIDLimit},
		{"x-hwid-not-supported", 404, ErrHWIDNotSupported},
		{"x-hwid-not-supported", 403, ErrHWIDNotSupported},
	} {
		t.Run(tc.header+http.StatusText(tc.status), func(t *testing.T) {
			var mu sync.Mutex
			calls := 0
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				calls++
				if r.URL.Path == "/source/mihomo" {
					w.Header().Set(tc.header, "true")
					w.WriteHeader(tc.status)
					return
				}
				_, _ = w.Write([]byte(yamlBody))
			}))
			defer srv.Close()
			client := NewClient("test")
			client.HTTP = srv.Client()
			body, _, err := client.Fetch(context.Background(), srv.URL+"/source", "TESTDEVICE00000001", DeviceInfo{})
			mu.Lock()
			defer mu.Unlock()
			if !errors.Is(err, tc.want) || len(body) != 0 || calls != 1 {
				t.Fatalf("explicit refusal not respected: requests=%d, accepted=%t", calls, err == nil)
			}
		})
	}
}

func TestPlain404FallbackTLS(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		paths = append(paths, r.URL.Path)
		if r.URL.Path == "/source/mihomo" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(yamlBody))
	}))
	defer srv.Close()
	client := NewClient("test")
	client.HTTP = srv.Client()
	body, _, err := client.Fetch(context.Background(), srv.URL+"/source", "TESTDEVICE00000001", DeviceInfo{})
	mu.Lock()
	defer mu.Unlock()
	if err != nil || string(body) != yamlBody || strings.Join(paths, ",") != "/source/mihomo,/source" {
		t.Fatal("ordinary 404 must still try the original subscription URL")
	}
}
