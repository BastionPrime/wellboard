package migration

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"

	"github.com/wellboard/wellboard/internal/model"
)

func TestManualBuiltinInfo(t *testing.T) {
	const config = `mode: rule
proxies: [{name: HiddenServer}]
proxy-groups:
  - {name: HiddenSelector, type: select, proxies: [DIRECT, HiddenServer, REJECT, HiddenUnsupported]}
  - {name: HiddenUnsupported, type: url-test, proxies: [HiddenServer]}
rules: ["DOMAIN,test.invalid,HiddenSelector", "MATCH,HiddenSelector"]
`
	policy, err := parsePolicyWithLists([]byte(config), nil, true)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := &nikkiSelectionSnapshot104{configDigest: policy.digest, selectors: []nikkiSelector104{{name: "HiddenSelector", kind: "Selector", now: "REJECT", all: policy.groups["HiddenSelector"].members}}}
	_, targets, err := policy.resolveChecked(Staged{}, model.Profile{}, snapshot, func(string) bool { return true })
	if !errors.Is(err, ErrNikkiRules104) || targets != nil {
		t.Fatal("accepted an unsupported selector")
	}
	x := NikkiBuiltinDiagnostic(errors.Join(ErrSnapshot, err))
	if x == nil || x.Strategy != "select" || x.Depth != 1 || x.Members != 4 || x.Active != 3 || x.Choice != "reject" || x.Direct != 1 || x.Reject != 1 || x.Servers != 1 || x.Other != 1 || x.SkippedKind != "group_url_test" || x.References != 2 || x.Last != "same" {
		t.Fatal("wrong diagnostic")
	}
	body, e := json.Marshal(x)
	if e != nil || bytes.Contains(body, []byte("Hidden")) || NikkiBuiltinDiagnostic(ErrSnapshot) != nil || NikkiBuiltinDiagnostic(routeFailure("unknown", 0, 0)) != nil {
		t.Fatal("unsafe diagnostic")
	}
}
