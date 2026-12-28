package migration

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
)

func TestManualSelectorHandoff(t *testing.T) {
	config := strings.ReplaceAll(nestedConfig104, "type: fallback", "type: select") + "\n"
	config = strings.Replace(config, "rules:", "  - {name: Unused, type: select, proxies: [One]}\nrules:", 1)
	state := strings.ReplaceAll(nestedState104, `"type":"fallback"`, `"type":"select"`)
	old, err := Import104([]byte(state), []byte("synthetic-hwid-104\n"+strings.Repeat("ba", 32)+"\n"), nil)
	if err != nil {
		t.Fatal(err)
	}
	profile := model.Profile{ID: "initial", SchemaVersion: 1, Revision: 1, Subscriptions: []model.Subscription{{ID: "feed", Name: "Feed", URLRef: "ref", Enabled: true}}, DefaultAction: model.RouteAction{Kind: "BLOCK"}}
	dir := t.TempDir()
	if err := addInventory104(old, &profile, store.Vault{Root: filepath.Join(dir, "proxies")}); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(profile)
	if err != nil || !model.StrictJSON(raw, &profile) {
		t.Fatal("invalid base profile")
	}
	parse := func() *nikkiPolicy104 {
		p, err := parsePolicyWithLists([]byte(config), nil, true)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := parse()
	names, _ := p.requiredSelectors()
	if !slices.Equal(names, []string{"Pool", "First"}) {
		t.Fatal("incorrect selector dependency traversal")
	}
	live := func() []nikkiSelector104 {
		return []nikkiSelector104{{name: "Pool", kind: "Selector", now: "Two", all: []string{"First", "Two"}}, {name: "First", kind: "Selector", now: "One", all: []string{"One"}}}
	}
	proof := map[string]string{"First": "One"}
	for _, mode := range []string{"missing", "disagreement", "wrong_order", "foreign", "empty", "missing_child"} {
		s := &manualSelection{}
		v := live()
		cache := map[string]string{"First": "One"}
		switch mode {
		case "missing":
			cache = nil
		case "disagreement":
			cache["Pool"] = "First"
		case "wrong_order":
			slices.Reverse(v[0].all)
		case "foreign":
			v[1].name = "Unused"
		case "empty":
			v[0].now = ""
		case "missing_child":
			v = v[:1]
		}
		if err := s.record(p, v, cache); !errors.Is(err, ErrNikkiRules104) || s.captured != nil || p.selection != nil {
			t.Fatalf("invalid evidence: %s", mode)
		}
	}
	s := &manualSelection{first: 1, total: 1, read: func() ([]nikkiSelector104, string) { return live(), "" }}
	rows := live()
	if err := s.record(p, rows, proof); err != nil {
		t.Fatal(err)
	}
	rows[0].all[0] = "mutated"
	if s.verify() != nil {
		t.Fatal("capture shared mutable storage")
	}
	for _, mode := range []string{"change", "order", "count", "peer"} {
		s.read = func() ([]nikkiSelector104, string) {
			v := live()
			switch mode {
			case "change":
				v[0].now = "First"
			case "order":
				slices.Reverse(v[0].all)
			case "count":
				v = v[:1]
			case "peer":
				return nil, "selector_peer_changed"
			}
			return v, ""
		}
		if !errors.Is(s.verify(), ErrNikkiRules104) {
			t.Fatal("drift accepted", mode)
		}
	}
	s.frozen = true
	s.read = nil
	after := parse()
	if err := s.bind("", after); err != nil {
		t.Fatal("failed to replay verified choices")
	}
	got, err := after.applyChecked(old, profile, dir, func(string) bool { return true })
	if err != nil || !got.Standalone() || len(got.ServerGroups) != 2 {
		t.Fatal("invalid replayed profile", err)
	}
	choices := make(map[string]string)
	for _, g := range got.ServerGroups {
		choices[g.ID] = g.SelectedID
	}
	if choices["inner"] != "s1" || choices["outer"] != "s2" {
		t.Fatal("wrong selection in replayed profile")
	}
	after = parse()
	after.digest = store.Digest(nil)
	if s.bind("", after) == nil {
		t.Fatal("snapshot transferred to a different configuration")
	}
	if (&manualSelection{frozen: true}).bind("", parse()) == nil {
		t.Fatal("missing proof accepted after stop")
	}
	if _, err := parse().applyChecked(old, profile, dir, func(string) bool { return true }); err == nil {
		t.Fatal("offline-only path guessed selector")
	}
}

func TestManualSelectorDriftBeforeStaging(t *testing.T) {
	state := ServicePIDs104{Nikki: 43, NikkiSupervisor: 42, NikkiPolicy: strings.Repeat("a", 64), NikkiLAN: "br-lan"}
	plan, err := state.ManualPlan()
	if err != nil {
		t.Fatal(err)
	}
	sel := &manualSelection{first: 6, total: 90, captured: &nikkiSelectionSnapshot104{selectors: []nikkiSelector104{{name: "pool", now: "original"}}}}
	now := "original"
	sel.read = func() ([]nikkiSelector104, string) { return []nikkiSelector104{{name: "pool", now: now}}, "" }
	req := manualBindRequest{selection: sel, id: strings.Repeat("a", 32)}
	guard := func() error { return nil }
	read := func() (ServicePIDs104, error) { return state, nil }
	pre := func(r manualBindRequest, _ string, _ func() (ServicePIDs104, error), _ func() error, _ bool, _ ManualProfileCheck) (manualBindRequest, error) {
		r.services = plan
		return r, nil
	}
	_, err = stopPreparedManualWithSteps(req, "candidate", nil, read, guard, func(string) error { return nil }, func(ServicePIDs104, func() error) error { t.Fatal("stopped after drift"); return nil }, func(ServicePIDs104, func() error) error { now = "different"; return nil }, pre, func(manualBindRequest, func() error) (manualJournal, error) {
		t.Fatal("staged after drift")
		return manualJournal{}, nil
	})
	if c, i, n := NikkiRouteDiagnostic(err); c != "selector_changed" || i != 6 || n != 90 {
		t.Fatal("missing drift diagnostic")
	}
}
