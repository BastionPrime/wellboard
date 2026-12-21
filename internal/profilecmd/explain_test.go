package profilecmd

import (
	"encoding/json"
	"github.com/wellboard/wellboard/internal/apply"
	c "github.com/wellboard/wellboard/internal/contracts"
	"strings"
	"testing"
)

func TestExplainGolden(t *testing.T) {
	h, raw := fixture(t)
	var g struct {
		PC1 []struct {
			Domain, Rule string
			Action       struct{ Kind, Target string }
		}
	}
	if json.Unmarshal(read(t, "../../test/golden/routing/acceptance-18.3.json"), &g) != nil || len(g.PC1) != 5 {
		t.Fatal("golden")
	}
	for _, row := range g.PC1 {
		for _, device := range []string{"pc1", "pc2"} {
			for _, proto := range []string{"tcp", "udp"} {
				for _, family := range []int{4, 6} {
					q := c.Request{DeviceID: device, Destination: row.Domain, Protocol: proto, Family: family, Port: 443}
					input := encode(t, map[string]any{"plan": apply.Plan{Profile: raw, Sources: map[string]string{}}, "query": q})
					data := call(t, h, "explain", input, true)
					var r c.Route
					if err := json.Unmarshal(data, &r); err != nil || r.Revision == 0 || len(r.Trace) == 0 || strings.Contains(string(data), "secret_ref") {
						t.Fatal("invalid response", err)
					}
					rule, kind, target := row.Rule, row.Action.Kind, row.Action.Target
					if device == "pc2" {
						rule, kind, target = "DEVICE-BYPASS", "BYPASS", ""
					}
					if rule == "default" {
						rule = ""
					}
					if r.RuleID != rule || r.Kind != kind || r.TargetID != target {
						t.Fatalf("%s %s: %s %s %s", device, row.Domain, r.RuleID, r.Kind, r.TargetID)
					}
				}
			}
		}
	}
}
