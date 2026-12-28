package migration

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/model"
)

func TestManualProjectionSafety(t *testing.T) {
	const config = `mode: rule
proxies: [{name: North}, {name: South}]
proxy-groups:
  - {name: Pool, type: fallback, proxies: [North, South], ` + healthOptions + `}
  - {name: Alternative, type: url-test, proxies: [South]}
  - {name: Menu, type: select, proxies: [DIRECT, Pool, Alternative]}
rules: ["MATCH,Menu"]
`
	for _, mode := range []string{"no_cache", "no_pool_proof", "direct", "unsupported", "unknown", "cycle", "used_as_child", "no_match", "duplicate", "changed"} {
		t.Run(mode, func(t *testing.T) {
			data := config
			switch mode {
			case "unknown":
				data = strings.Replace(data, "Pool, Alternative", "Pool, Missing", 1)
			case "cycle":
				data = strings.Replace(data, "Pool, Alternative", "Pool, Menu", 1)
			case "used_as_child":
				data = strings.Replace(data, "rules:", "  - {name: Parent, type: fallback, proxies: [Menu]}\nrules:", 1)
			case "duplicate":
				data = strings.Replace(data, "Pool, Alternative", "Pool, Pool", 1)
			}
			p, err := parsePolicyWithLists([]byte(data), nil, true)
			if err != nil {
				t.Fatal(err)
			}
			entries := []nikkiSelector104{
				{name: "Menu", kind: "Selector", now: "Pool", all: slices.Clone(p.groups["Menu"].members)},
				{name: "Pool", kind: "Fallback", now: "South", all: []string{"North", "South"}, automatic: true},
			}
			proof := map[string]string{"Menu": "Pool"}
			switch mode {
			case "no_cache":
				proof = nil
			case "no_pool_proof":
				entries = entries[:1]
			case "direct":
				entries[0].now, proof["Menu"] = "DIRECT", "DIRECT"
			case "unsupported":
				entries[0].now, proof["Menu"] = "Alternative", "Alternative"
			case "changed":
				slices.Reverse(entries[0].all)
			}
			selection := &manualSelection{}
			err = selection.record(p, entries, proof)
			if mode == "no_pool_proof" || mode == "changed" {
				if !errors.Is(err, ErrNikkiRules104) || p.selection != nil {
					t.Fatal("incomplete proof accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			choices, err := p.selections(p.selection)
			if err != nil || p.selectedPool("Menu", choices["Menu"], choices) != (mode == "no_match") {
				t.Fatal("unexpected projection eligibility")
			}
			_, actions, err := p.resolveChecked(Staged{}, model.Profile{}, p.selection, func(string) bool { return true })
			if actions != nil || !errors.Is(err, ErrNikkiRules104) || p.projection != (ManualProjection{}) {
				t.Fatal("accepted unsafe projection")
			}
		})
	}
}

func TestManualProjectionDynamicChoice(t *testing.T) {
	const config = `mode: rule
proxies: [{name: North}, {name: South}]
proxy-groups:
  - {name: Pool, type: fallback, proxies: [North, South], ` + healthOptions + `}
  - {name: Automatic, type: url-test, include-all: true}
  - {name: Menu, type: select, proxies: [Pool, DIRECT, Automatic]}
rules: ["MATCH,Menu"]
`
	for _, current := range []string{"Pool", "DIRECT", "Automatic"} {
		p, err := parsePolicyWithLists([]byte(config), nil, true)
		if err != nil || p.skipped["Automatic"] != "group_dynamic" {
			t.Fatal("dynamic group misclassified")
		}
		live := []nikkiSelector104{
			{name: "Menu", kind: "Selector", now: current, all: []string{"Pool", "DIRECT", "Automatic"}},
			{name: "Pool", kind: "Fallback", now: "South", all: []string{"North", "South"}, automatic: true},
		}
		sel := &manualSelection{read: func() ([]nikkiSelector104, string) { return live, "" }}
		if err := sel.record(p, live, map[string]string{"Menu": current}); err != nil || sel.verify() != nil {
			t.Fatal("invalid fixture")
		}
		choices, err := p.selections(sel.captured)
		if err != nil || p.selectedPool("Menu", current, choices) != (current == "Pool") {
			t.Fatal("incorrect active branch")
		}
		if current == "Pool" {
			live[0].now = "Automatic"
			if !errors.Is(sel.verify(), ErrNikkiRules104) {
				t.Fatal("accepted change to automatic selector")
			}
		}
	}
}
