package routing_test

import (
	. "github.com/wellboard/wellboard/internal/routing"
	"testing"
)

func TestNestedGroupChoice(t *testing.T) {
	_, inv, s := scenario()
	p := Profile{Default: Action{Kind: Group, Target: "choice"}}
	s.Groups = map[string]Pool{
		"choice": {Members: []string{"auto", "manual"}, Selected: "auto"},
		"auto":   {Members: []string{"fi", "nl"}, Ordered: true},
		"manual": {Members: []string{"de", "fr"}, Selected: "fr"},
	}
	check := func(want Action) {
		t.Helper()
		c := valid(t, p, inv, s)
		got := c.Simulate(Flow{Protocol: "TCP", DstPort: 443})
		if got.Action != want {
			t.Fatalf("want %v, got %+v", want, got)
		}
	}
	check(vpn("fi"))
	s.Servers["fi"] = Endpoint{}
	check(vpn("nl"))
	s.Servers["nl"] = Endpoint{}
	check(block)
	choice := s.Groups["choice"]
	choice.Selected = "manual"
	s.Groups["choice"] = choice
	check(vpn("fr"))
	s.Servers["fr"] = Endpoint{}
	check(block)
	for name, pool := range map[string]Pool{"cycle": {Members: []string{"choice"}, Ordered: true}, "missing": {Members: []string{"absent"}, Ordered: true}, "duplicate": {Members: []string{"de", "de"}, Ordered: true}} {
		s.Groups["manual"] = pool
		if len(Compile(p, inv, s).Errors) == 0 {
			t.Errorf("accepted %s", name)
		}
	}
}
