package migration

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	bolt "github.com/metacubex/bbolt"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/nikki"
	"github.com/wellboard/wellboard/internal/routing"
)

const (
	menuMainURL = "https://source.example.invalid/private/first"
	menuFileURL = "https://second.example.invalid/private/second"
)

type menuFixture struct {
	root, config string
	feeds        NikkiSources104
	ids          map[string]string
	servers      map[string][]model.Server
	entries      []nikkiSelector104
	proof        map[string]string
}

func makeMenuFixture(t *testing.T) menuFixture {
	t.Helper()
	parent := t.TempDir()
	manualUCIMust(t, os.Chmod(parent, 0700))
	root := filepath.Join(parent, "restored")
	for _, dir := range []string{"config", "wellboard", "nikki/run", "nikki/subscriptions"} {
		manualUCIMust(t, os.MkdirAll(filepath.Join(root, dir), 0700))
	}
	write := func(name, data string) {
		t.Helper()
		manualUCIMust(t, os.WriteFile(filepath.Join(root, name), []byte(data), 0600))
	}
	write("config/nikki", "config subscription 'first'\nconfig subscription 'second'\n")
	write("wellboard/state.json", `{"version":3,"sources":[],"servers":[]}`)
	proxies := func(section, prefix string, size, offset int) (string, []string) {
		var b strings.Builder
		b.WriteString("proxies:\n")
		var names []string
		for i := 1; i <= size; i++ {
			name := fmt.Sprintf("%s%02d", prefix, i)
			names = append(names, name)
			fmt.Fprintf(&b, "  - {name: %s, type: ss, udp: true, server: 203.0.113.%d, port: %d, cipher: aes-128-gcm, password: synthetic-proxy-%d}\n", name, offset+i, 18000+offset+i, offset+i)
		}
		write("nikki/subscriptions/"+section+".yaml", b.String())
		return b.String(), names
	}
	main, names := proxies("first", "Edge", 15, 0)
	_, other := proxies("second", "Link", 6, 15)
	for i := range other {
		other[i] = "[source] " + other[i]
	}
	config := "mode: rule\n" + main + `proxy-providers:
  Provider: {type: file, path: ../subscriptions/second.yaml, override: {additional-prefix: '[source] '}}
proxy-groups:
  - {name: Transit, type: fallback, proxies: [` + strings.Join(names[:14], ", ") + `], ` + healthOptions + `}
  - {name: Menu, type: select, proxies: [Transit, Manual, DIRECT, ByFeed]}
  - {name: Manual, type: select, proxies: [Edge03, Edge09]}
  - {name: ByFeed, type: select, use: [Provider], empty-fallback: REJECT, hidden: true}
  - {name: Other, type: select, proxies: [` + strings.Join(names, ", ") + `]}
rules:
`
	var rules strings.Builder
	for i := 1; i <= 88; i++ {
		target := "REJECT"
		if i >= 35 && i < 68 {
			target = "Transit"
		}
		fmt.Fprintf(&rules, "  - DOMAIN,node%d.invalid,%s\n", i, target)
	}
	config += rules.String() + "  - MATCH,Menu\n  - MATCH,Other\n"
	write("nikki/run/config.yaml", config)
	feeds, err := readNikkiSources104(filepath.Join(root, "config/nikki"), func(context.Context) ([]nikki.SubscriptionEntry, error) {
		return []nikki.SubscriptionEntry{{URL: menuMainURL, Name: "Main", Sections: []string{"first"}}, {URL: menuFileURL, Name: "Extra", Sections: []string{"second"}}}, nil
	})
	manualUCIMust(t, err)
	ids := map[string]string{menuMainURL: "initial_main", menuFileURL: "initial_file"}
	servers, err := readManualCache(root, feeds, ids)
	manualUCIMust(t, err)
	entries := []nikkiSelector104{
		{name: "Transit", kind: "Fallback", all: names[:14], now: names[6], automatic: true, udpKnown: true, udp: true},
		{name: "Menu", kind: "Selector", all: []string{"Transit", "Manual", "DIRECT", "ByFeed"}, now: "Transit", udpKnown: true, udp: true},
		{name: "Manual", kind: "Selector", all: []string{"Edge03", "Edge09"}, now: "Edge09", udpKnown: true, udp: true},
		{name: "ByFeed", kind: "Selector", all: other, now: other[3], udpKnown: true, udp: true},
		{name: "Other", kind: "Selector", all: names, now: names[0], udpKnown: true, udp: true},
	}
	proof := map[string]string{"Menu": "Transit", "Manual": "Edge09", "ByFeed": other[3], "Other": names[0]}
	return menuFixture{root, config, feeds, ids, servers, entries, proof}
}

func (f menuFixture) bind(t *testing.T) *nikkiPolicy104 {
	t.Helper()
	p, err := parsePolicyWithLists([]byte(f.config), nil, true)
	manualUCIMust(t, err)
	manualUCIMust(t, p.bindRouteMenu(f.feeds, f.ids, f.servers))
	return p
}

func TestManualChoicesImport(t *testing.T) {
	f := makeMenuFixture(t)
	p := f.bind(t)
	names, pos := p.requiredSelectors()
	if !slices.Equal(names, []string{"Transit", "Menu", "Manual", "ByFeed", "Other"}) || pos["ByFeed"] != 89 || pos["Other"] != 90 {
		t.Fatal("selector evidence must include the inactive branches in order")
	}
	manualSelectorFixtureDB(t, filepath.Join(f.root, "nikki/run", manualSelectorCacheName), func(tx *bolt.Tx) error {
		bucket, err := tx.CreateBucket([]byte("selected"))
		if err != nil {
			return err
		}
		for name, selected := range f.proof {
			if err := bucket.Put([]byte(name), []byte(selected)); err != nil {
				return err
			}
		}
		return nil
	})
	proof, err := readManualSelectorCache(f.root, names[1:])
	manualUCIMust(t, err)
	s := &manualSelection{read: func() ([]nikkiSelector104, string) { return f.entries, "" }}
	manualUCIMust(t, s.record(p, f.entries, proof))
	manualUCIMust(t, s.verify())
	f.entries[3].now = f.entries[3].all[0]
	if !errors.Is(s.verify(), ErrNikkiRules104) {
		t.Fatal("ignored late file selection change")
	}
	s.frozen, s.read = true, nil
	s.projection = ManualProjection{SelectedBranches: 1, InactiveChoices: 3, PreservedChoices: 4, FirstMatch: "tcp_udp"}
	compiled := false
	err = compileManualRoutesWithSelection(f.root, f.feeds, func(_, _ string, profile model.Profile) error {
		compiled = true
		checkMenuRoutes(t, profile)
		return nil
	}, func() error { return nil }, s)
	if err != nil || !compiled {
		reason, index, total := NikkiRouteDiagnostic(err)
		t.Fatal("menu import", err, reason, index, total)
	}
}

func checkMenuRoutes(t *testing.T, profile model.Profile) {
	t.Helper()
	if !profile.Standalone() || len(profile.Subscriptions) != 2 || len(profile.Servers) != 21 || len(profile.ServerGroups) != 4 || len(profile.Rules) != 89 {
		t.Fatal("lost part of the routing profile")
	}
	groups := map[string]model.ServerGroup{}
	byName := map[string]model.ProfileServer{}
	endpoints := map[string]routing.Endpoint{}
	for _, g := range profile.ServerGroups {
		groups[g.Name] = g
	}
	for _, s := range profile.Servers {
		byName[s.Name] = s
		endpoints[s.ID] = routing.Endpoint{Available: true}
	}
	pool, manual, file, last := groups["Transit"], groups["Manual"], groups["ByFeed"], groups["Other"]
	if pool.HealthCheck != model.HealthCheckHTTPS204 || len(pool.ServerIDs) != 14 || pool.SelectedID != "" ||
		!slices.Equal(manual.ServerIDs, []string{byName["Edge03"].ID, byName["Edge09"].ID}) || manual.SelectedID != byName["Edge09"].ID || manual.SubscriptionID != "" ||
		len(file.ServerIDs) != 6 || file.SubscriptionID == "" || file.SubscriptionID == "initial_file" || file.SelectedID != byName["Link04"].ID ||
		len(last.ServerIDs) != 15 || last.SelectedID != byName["Edge01"].ID || profile.DefaultAction.TargetID != last.ID || profile.DefaultFailover == nil || profile.DefaultFailover.Kind != "BLOCK" {
		t.Fatal("lost a group binding or saved choice")
	}
	for i, id := range file.ServerIDs {
		s := byName[fmt.Sprintf("Link%02d", i+1)]
		if s.SubscriptionID != file.SubscriptionID || s.ID != id {
			t.Fatal("file membership changed")
		}
	}
	r := &profile.Rules[88]
	want := []model.RouteAction{{Kind: "GROUP", TargetID: pool.ID}, {Kind: "GROUP", TargetID: manual.ID}, {Kind: "DIRECT"}, {Kind: "GROUP", TargetID: file.ID}}
	if r.ID != "nikki_89" || r.Action != want[0] || !slices.Equal(r.ActionChoices, want) || r.Failure.Kind != "BLOCK" {
		t.Fatal("incorrect menu")
	}
	for i, rule := range profile.Rules[:88] {
		if rule.ActionChoices != nil || (i >= 34 && i < 67) != (rule.Action == want[0]) {
			t.Fatal("changed earlier rule", i+1)
		}
	}
	for i, action := range want {
		r.Action = action
		wire, err := json.Marshal(profile)
		var reloaded model.Profile
		if err != nil || !model.StrictJSON(wire, &reloaded) || !reloaded.Standalone() || !slices.Equal(reloaded.Rules[88].ActionChoices, want) {
			t.Fatal("menu JSON roundtrip", i)
		}
		for _, private := range []string{"https://", "synthetic-proxy", "203.0.113.", "[source]", "second.yaml", "initial_file"} {
			if bytes.Contains(wire, []byte(private)) {
				t.Fatal("private or transient data in profile")
			}
		}
		c := routing.CompileV0(wire, nil, routing.Sources{Servers: endpoints})
		checks := 33
		if i == 0 {
			checks++
		}
		if len(c.Errors) != 0 || len(c.CoreConfig.HealthCheck) != checks {
			t.Fatal("menu compile", i, len(c.CoreConfig.HealthCheck), c.Errors)
		}
		for pos, mode := range c.CoreConfig.HealthCheck {
			if mode != model.HealthCheckHTTPS204 || !slices.Equal(c.CoreConfig.Fallback[pos], pool.ServerIDs[1:]) || !strings.HasSuffix(c.CoreConfig.Rules[pos], ","+pool.ServerIDs[0]) {
				t.Fatal("changed polling group", i, pos)
			}
		}
		for _, choices := range c.CoreConfig.Fallback {
			if slices.Contains(choices, "DIRECT") {
				t.Fatal("direct fallback")
			}
		}
		for _, proto := range []string{"tcp", "udp"} {
			flow := routing.Flow{Domain: "unmatched.invalid", Protocol: proto, DstPort: 443}
			d := c.Simulate(flow)
			if d.RuleID != "nikki_89" || d.Action.Target != []string{pool.ServerIDs[0], manual.SelectedID, "", file.SelectedID}[i] || (d.Action.Kind == routing.Direct) != (i == 2) || (i == 0 && d.Next.Target != pool.ServerIDs[1]) || (i != 0 && d.Next.Kind != "") {
				t.Fatal("unintended route", proto, i, d.RuleID, d.Action, d.Next)
			}
			flow.Domain = "node35.invalid"
			if d := c.Simulate(flow); d.RuleID != "nikki_35" || d.Action.Target != pool.ServerIDs[0] || d.Next.Target != pool.ServerIDs[1] {
				t.Fatal("other VPN traffic changed")
			}
		}
		if i == 3 {
			endpoints[file.SelectedID] = routing.Endpoint{}
			c = routing.CompileV0(wire, nil, routing.Sources{Servers: endpoints})
			if len(c.Errors) != 0 || c.Simulate(routing.Flow{Domain: "unmatched.invalid", Protocol: "tcp"}).Action.Kind != routing.Block {
				t.Fatal("lost BLOCK on unavailable manual selection")
			}
		}
	}
}

func TestManualChoicesRefusals(t *testing.T) {
	f := makeMenuFixture(t)
	for _, tc := range [][2]string{
		{"../subscriptions/second.yaml", "../subscriptions/../second.yaml"},
		{"../subscriptions/second.yaml", "/etc/nikki/subscriptions//second.yaml"},
		{"../subscriptions/second.yaml", "../subscriptions/unknown.yaml"},
		{"type: file", "type: http"}, {"type: file", "type: file, url: 'https://other.invalid/private'"},
		{"type: file", "type: file, interval: 60"}, {"additional-prefix:", "additional-suffix:"},
		{"'[source] '", "''"}, {"'[source] '", "'bad/'"}, {"use: [Provider]", "use: [Provider, Extra]"},
		{"empty-fallback: REJECT", "empty-fallback: DIRECT"}, {"hidden: true", "disable-udp: true"},
		{"hidden: true", "filter: x"}, {"hidden: true", "include-all: true"}, {"hidden: true", "other: 1"},
		{"Manual, DIRECT, ByFeed", "Manual, DIRECT"}, {"Manual, DIRECT, ByFeed", "Manual, DIRECT, Manual"},
		{"Edge03, Edge09", "Edge03, Edge15"}, {"Edge03, Edge09", "Edge03, DIRECT"},
		{"node1.invalid,REJECT", "node1.invalid,Menu"}, {"type: file", "type: file, override-unknown: true"},
		{"  - {name: Transit", "  - {name: '[source] Link02', type: select, proxies: [Edge01]}\n  - {name: Transit"},
	} {
		data := strings.Replace(f.config, tc[0], tc[1], 1)
		if data == f.config {
			t.Fatal("bad fixture", tc)
		}
		p, err := parsePolicyWithLists([]byte(data), nil, true)
		if err == nil {
			err = p.bindRouteMenu(f.feeds, f.ids, f.servers)
		}
		if !errors.Is(err, ErrNikkiRules104) || p != nil && p.menu != nil {
			t.Fatal("unsafe menu accepted", tc)
		}
	}
	p, err := parsePolicyWithLists([]byte(strings.Replace(f.config, "../subscriptions/", "/etc/nikki/subscriptions/", 1)), nil, true)
	manualUCIMust(t, err)
	manualUCIMust(t, p.bindRouteMenu(f.feeds, f.ids, f.servers))
	for _, name := range []string{"Manual", "ByFeed", "Menu", "Other"} {
		prior := f.proof[name]
		delete(f.proof, name)
		s := &manualSelection{}
		if !errors.Is(s.record(p, f.entries, f.proof), ErrNikkiRules104) || s.captured != nil {
			t.Fatal("missing proof accepted", name)
		}
		f.proof[name] = prior
	}
	for _, i := range []int{2, 3} {
		v := slices.Clone(f.entries)
		v[i].udp = false
		if (&manualSelection{}).record(p, v, f.proof) == nil {
			t.Fatal("UDP evidence ignored", i)
		}
		v[i].udp = true
		v[i].all = slices.Clone(v[i].all)
		slices.Reverse(v[i].all)
		if (&manualSelection{}).record(p, v, f.proof) == nil {
			t.Fatal("member order ignored", i)
		}
	}
	v := slices.Clone(f.entries)
	v[1].now, f.proof["Menu"] = "DIRECT", "DIRECT"
	if (&manualSelection{}).record(p, v, f.proof) == nil {
		t.Fatal("silently imported a different active mode")
	}
}

func TestManualChoicesReplay(t *testing.T) {
	for _, change := range []string{"order", "settings", "source", "udp", "alias", "disabled", "duplicate", "foreign", "cache", "redirect"} {
		t.Run(change, func(t *testing.T) {
			f := makeMenuFixture(t)
			p := f.bind(t)
			s := &manualSelection{}
			manualUCIMust(t, s.record(p, f.entries, f.proof))
			s.frozen = true
			members := f.servers["initial_file"]
			switch change {
			case "order":
				slices.Reverse(members)
			case "settings":
				members[3].Raw["password"] = "modified-synthetic-value"
			case "source":
				f.feeds.sections[menuMainURL] = []string{"first", "second"}
			case "udp":
				members[1].Raw["udp"] = false
			case "alias":
				f.servers["initial_main"][3].Name = f.entries[3].all[2]
			case "disabled":
				members[2].Disabled = true
			case "duplicate":
				members[0] = members[1]
			case "foreign":
				members[2].SourceID = "initial_main"
			case "cache":
				s.captured.selectors[3].explicit = ""
			case "redirect":
				const u = "https://changed.example.invalid/source"
				f.feeds.urls[1] = u
				f.feeds.sections[u] = []string{"second"}
				f.ids[u] = "initial_file"
			}
			after, err := parsePolicyWithLists([]byte(f.config), nil, true)
			manualUCIMust(t, err)
			err = after.bindRouteMenu(f.feeds, f.ids, f.servers)
			if err == nil {
				err = s.bind(f.root, after)
			}
			if !errors.Is(err, ErrNikkiRules104) || after.selection != nil {
				t.Fatal("unverified replay")
			}
		})
	}
}
