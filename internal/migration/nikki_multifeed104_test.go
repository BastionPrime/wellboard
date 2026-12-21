package migration

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/subscription"
)

func TestNikkiMultiFeed104(t *testing.T) {
	const secondURL = "https://two.example.invalid/synthetic-multifeed"
	const otherPassword = "synthetic-other-one"
	config := strings.Replace(nestedConfig104, "  - MATCH,Pool", "  - IP-CIDR,203.0.113.5/32,DIRECT,no-resolve\n  - MATCH,Pool", 1)
	for _, tc := range []struct {
		name   string
		ok     bool
		change func(*model.State)
	}{
		{name: "exact_match_across_feeds", ok: true},
		{name: "exact_match_last", ok: true, change: func(s *model.State) {
			s.Servers[0], s.Servers[2] = s.Servers[2], s.Servers[0]
		}},
		{name: "only_password_differs", ok: true, change: func(s *model.State) {
			s.Servers[2].Raw["port"] = s.Servers[0].Raw["port"]
		}},
		{name: "second_feed_exact", ok: true, change: func(s *model.State) {
			s.Servers[0].SourceID, s.Servers[2].SourceID = s.Servers[2].SourceID, s.Servers[0].SourceID
		}},
		{name: "identical_disabled_copy", change: func(s *model.State) {
			s.Servers[2].Raw = maps.Clone(s.Servers[0].Raw)
			s.Servers[2].Disabled = true
		}},
		{name: "identical_One_in_both_feeds", change: func(s *model.State) {
			s.Servers[2].Raw = maps.Clone(s.Servers[0].Raw)
		}},
		{name: "no_exact_match", change: func(s *model.State) {
			s.Servers[0].Raw["port"] = 18446
		}},
		{name: "exact_node_stale", change: func(s *model.State) {
			s.Servers[0].Stale = true
		}},
		{name: "exact_node_disabled", change: func(s *model.State) {
			s.Servers[0].Disabled = true
		}},
		{name: "exact_feed_disabled", change: func(s *model.State) {
			s.Sources[0].Enabled = false
		}},
		{name: "unique_names", ok: true, change: func(s *model.State) {
			s.Servers[2].Name = "Spare"
			s.Servers[2].Raw["name"] = "Spare"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var state model.State
			if err := json.Unmarshal([]byte(nestedState104), &state); err != nil {
				t.Fatal(err)
			}
			state.Sources = append(state.Sources, model.Source{
				ID: "feed-two", Kind: "subscription", Name: "Second Feed", URL: secondURL, Enabled: true,
			})
			state.Servers[1].SourceID = "feed-two"
			other := state.Servers[0]
			other.ID, other.SourceID = "s3", "feed-two"
			other.Raw = maps.Clone(other.Raw)
			other.Raw["port"], other.Raw["password"] = 18445, otherPassword
			state.Servers = append(state.Servers, other)
			if tc.change != nil {
				tc.change(&state)
			}
			policy, err := parsePolicy104([]byte(config))
			if err != nil {
				t.Fatalf("parse active YAML: %v", err)
			}
			data, err := json.Marshal(state)
			if err != nil {
				t.Fatal(err)
			}
			hwid := "synthetic-hwid-104"
			key := strings.Repeat("ba", 32)
			files := map[string][]byte{"state.json": data, "hwid": []byte(hwid + "\n" + key + "\n")}
			stage := t.TempDir()
			if err := os.Chmod(stage, 0700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(stage, "routes.json")
			_, err = writeProfile104(stage, files, withRoutes104, nil, &NikkiSources104{policy: policy})
			if !tc.ok {
				if !errors.Is(err, ErrNikkiRules104) {
					t.Fatalf("wanted ErrNikkiRules104, got %v", err)
				}
				if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("rejected policy left routes.json or unexpected stat error: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("writeProfile104: %v", err)
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			for _, private := range []string{state.Sources[0].URL, secondURL, "sample", "backup", otherPassword, "203.0.113.2", hwid, key, `"raw"`, `"password"`} {
				if bytes.Contains(raw, []byte(private)) {
					t.Fatal("private value leaked into routes.json")
				}
			}
			var p model.Profile
			if err := json.Unmarshal(raw, &p); err != nil || p.Validate() != nil {
				t.Fatal("invalid public routes profile")
			}
			subs := make(map[string]string)
			for _, sub := range p.Subscriptions {
				if !sub.Enabled || sub.URLRef == "" {
					t.Fatal("subscription lost its enabled state or URL reference")
				}
				subs[sub.ID] = sub.URLRef
			}
			if len(p.Subscriptions) != 2 || subs["feed"] == "" || subs["feed-two"] == "" || subs["feed"] == subs["feed-two"] {
				t.Fatal("both separate subscriptions must survive")
			}
			servers := make(map[string][2]string)
			for _, server := range p.Servers {
				if server.Disabled || server.Missing || server.SecretRef == "" {
					t.Fatal("server lost its available state or proxy reference")
				}
				servers[server.ID] = [2]string{server.Name, server.SubscriptionID}
			}
			extraName := "One"
			if tc.name == "unique_names" {
				extraName = "Spare"
			}
			wantServers := map[string][2]string{"s1": {"One", "feed"}, "s2": {"Two", "feed-two"}, "s3": {extraName, "feed-two"}}
			if tc.name == "second_feed_exact" {
				wantServers["s1"], wantServers["s3"] = wantServers["s3"], wantServers["s1"]
			}
			if len(p.Servers) != 3 || !maps.Equal(servers, wantServers) {
				t.Fatalf("catalog changed: %v", servers)
			}
			groups := make(map[string]model.ServerGroup)
			for _, group := range p.ServerGroups {
				groups[group.Name] = group
			}
			first, pool := groups["First"], groups["Pool"]
			if len(p.ServerGroups) != 2 || first.ID != "inner" || first.Strategy != "fallback" || !slices.Equal(first.ServerIDs, []string{"s1"}) ||
				pool.ID != "outer" || pool.Strategy != "fallback" || !slices.Equal(pool.ServerIDs, []string{first.ID, "s2"}) {
				t.Fatal("expected First=[s1] from feed and Pool=[First,Two] in order")
			}
			if p.DefaultAction != (model.RouteAction{Kind: "GROUP", TargetID: pool.ID}) || len(p.Rules) != 1 {
				t.Fatal("expected a single rule before MATCH,Pool")
			}
			rule := p.Rules[0]
			if !rule.Enabled || rule.Priority != 1 || rule.Action != (model.RouteAction{Kind: "DIRECT"}) ||
				rule.Condition == nil || rule.Condition.Op != "cidr_no_resolve" || rule.Condition.Value != "203.0.113.5/32" {
				t.Fatal("expected IP-CIDR,203.0.113.5/32,DIRECT,no-resolve before MATCH,Pool")
			}
		})
	}
}

func TestNikkiMultiFeedFetch104(t *testing.T) {
	const hw = "synthetic-hwid-104"
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-hwid") != hw {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case "/a/mihomo":
			_, _ = w.Write([]byte(`proxies:
  - {name: One, type: ss, server: 203.0.113.2, port: 18443, cipher: aes-128-gcm, password: sample}
`))
		case "/b/mihomo":
			_, _ = w.Write([]byte(`proxies:
  - {name: One, type: ss, server: 203.0.113.2, port: 18445, cipher: aes-128-gcm, password: other}
  - {name: Two, type: ss, server: 203.0.113.2, port: 18444, cipher: aes-128-gcm, password: backup}
`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	client := subscription.NewClient("test")
	client.HTTP = srv.Client()
	files := map[string][]byte{"state.json": []byte(`{"version":3,"sources":[],"servers":[]}`), "hwid": []byte(hw + "\n" + strings.Repeat("ba", 32) + "\n")}
	old, err := Import104(files["state.json"], files["hwid"], nil)
	if err != nil {
		t.Fatal(err)
	}
	policy, err := parsePolicy104([]byte(nestedConfig104))
	if err != nil {
		t.Fatal(err)
	}
	a, b := srv.URL+"/a", srv.URL+"/b"
	feeds := NikkiSources104{urls: []string{b, a}, policy: policy}
	if err = feeds.loadNew(context.Background(), old, client); err != nil {
		t.Fatal(err)
	}
	stage := t.TempDir()
	if err = os.Chmod(stage, 0700); err != nil {
		t.Fatal(err)
	}
	report, err := writeProfile104(stage, files, withRoutes104, nil, &feeds)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(stage, "routes.json"))
	var profile model.Profile
	if err != nil || !model.StrictJSON(raw, &profile) || profile.Validate() != nil || bytes.Contains(raw, []byte(srv.URL)) || report.Subscriptions != 2 || report.Servers != 3 || len(profile.ServerGroups) != 2 {
		t.Fatal("wrong multi-feed profile")
	}
	groups := map[string]model.ServerGroup{}
	for _, g := range profile.ServerGroups {
		groups[g.Name] = g
	}
	first, pool := groups["First"], groups["Pool"]
	if len(feeds.loaded[a].servers) != 1 || len(feeds.loaded[b].servers) != 2 || !slices.Equal(first.ServerIDs, []string{feeds.loaded[a].servers[0].ID}) || !slices.Equal(pool.ServerIDs, []string{first.ID, feeds.loaded[b].servers[1].ID}) || profile.DefaultAction.TargetID != pool.ID {
		t.Fatal("nested multi-feed route changed")
	}
}
