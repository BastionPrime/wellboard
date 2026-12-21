package routing_test

import (
	. "github.com/wellboard/wellboard/internal/routing"
	"slices"
	"strings"
	"testing"
)

func TestFallbackPerEmittedRule(t *testing.T) {
	_, inv, s := scenario()
	s.Groups = map[string]Pool{"pool": {Members: []string{"fi", "nl"}, Ordered: true}}
	p := Profile{Default: vpn("fi"), Rules: []Rule{
		{ID: "web", Stage: User, Priority: 1, When: Is("domain", "example.com"), Action: vpn("fi"), Failover: []Action{vpn("de"), direct}},
		{ID: "other", Stage: User, Priority: 2, When: Is("dst-port", "7000"), Action: Action{Kind: Group, Target: "pool"}, Failover: []Action{block}},
	}}
	c := valid(t, p, inv, s)
	var guard, web, other bool
	for i, line := range c.CoreConfig.Rules {
		var want []string
		switch {
		case strings.HasSuffix(line, ",REJECT"):
			guard = true
		case strings.HasPrefix(line, "MATCH,"):
		case strings.Contains(line, "example.com"):
			web = true
			want = []string{"de", "DIRECT"}
		case strings.Contains(line, "7000"):
			other = true
			want = []string{"nl"}
		default:
			t.Fatalf("unexpected %q", line)
		}
		if !slices.Equal(c.CoreConfig.Fallback[i], want) {
			t.Fatalf("%q got %v want %v", line, c.CoreConfig.Fallback[i], want)
		}
	}
	if !guard || !web || !other {
		t.Fatal(c.CoreConfig.Rules)
	}
}
