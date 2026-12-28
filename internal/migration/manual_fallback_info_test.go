package migration

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/model"
)

func TestManualFallbackInfo(t *testing.T) {
	const config = `mode: rule
proxies: [{name: HiddenServer, type: ss}]
proxy-groups:
  - {name: 'rt:PrivateGroup', type: fallback, proxies: [HiddenServer, REJECT], url: 'https://private.invalid/a?token=forbidden', interval: 60, timeout: 5000, lazy: false, expected-status: '204', max-failed-times: 5, secret-extra: forbidden}
rules:
  - DOMAIN,example.org,DIRECT
  - MATCH,rt:PrivateGroup
`
	p, err := parsePolicyWithLists([]byte(config), nil, true)
	if err != nil {
		t.Fatal(err)
	}
	const row = `{"name":"rt:PrivateGroup","type":"Fallback","all":["HiddenServer","REJECT"],"now":"HiddenServer","fixed":""}`
	observeFallbacks([]byte(`{"proxies":[`+row+`]}`), p.rejectedFallbacks)
	_, actions, err := p.resolveChecked(Staged{}, model.Profile{}, nil, func(string) bool { return true })
	if !errors.Is(err, ErrNikkiRules104) || actions != nil {
		t.Fatal("unsupported group accepted")
	}
	if code, i, n := NikkiRouteDiagnostic(err); code != "fallback_options" || i != 2 || n != 2 {
		t.Fatal("wrong diagnostic category or position")
	}
	x := NikkiFallbackDiagnostic(errors.Join(ErrSnapshot, err))
	if x == nil || !x.Service || x.Probe != "other_https" || x.Interval != 60 || x.Timeout != 5000 || x.Expected != "no_content" || x.Lazy != "no" || x.Failures != 5 || x.Unknown != 1 || x.Servers != 1 || x.Reject != 1 || x.Terminal != "reject" || x.Live != "matched" || x.Fixed || x.Active != 1 || x.References != 1 {
		t.Fatal("incorrect description")
	}
	body, e := json.Marshal(x)
	if e != nil {
		t.Fatal(e)
	}
	for _, s := range []string{"private.invalid", "PrivateGroup", "forbidden", "secret-extra", "HiddenServer", "token", "https://"} {
		if strings.Contains(string(body), s) || strings.Contains(err.Error(), s) {
			t.Fatal("unsafe group value exposed")
		}
	}
	observeFallbacks([]byte(`{"proxies":[`+row+`]}`), p.rejectedFallbacks)
	if NikkiFallbackDiagnostic(p.fallbackFailure("rt:PrivateGroup", 2)).Live != "ambiguous" || x.Live != "matched" {
		t.Fatal("duplicate row or alias")
	}
	if NikkiFallbackDiagnostic(ErrSnapshot) != nil || NikkiFallbackDiagnostic(routeFailure("unknown", 0, 0)) != nil {
		t.Fatal("unexpected details")
	}
}

func TestManualFallbackInfoBounds(t *testing.T) {
	f := describeFallback("Group", []string{"A", "DIRECT"}, map[string]any{"url": "https://www.gstatic.com/generate_204", "interval": 9000001, "timeout": "secret", "lazy": "secret", "expected-status": []any{"secret"}})
	if f.info.Service || f.info.Probe != "standard" || f.info.Interval != -2 || f.info.Timeout != -2 || f.info.Lazy != "invalid" || f.info.Terminal != "direct" || f.info.Expected != "other" {
		t.Fatal("unchecked values escaped")
	}
}
