package migration

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/backup"
	"github.com/wellboard/wellboard/internal/model"
)

func TestRouteDiagnostic(t *testing.T) {
	const hidden = "privatefixture"
	const common = "mode: rule\nrules: [\"DOMAIN,domain.invalid,DIRECT\",\"RULE-SET," + hidden + ",DIRECT\",\"MATCH,REJECT\"]\n"
	for _, tc := range []struct{ header, want string }{
		{"", "list_missing"},
		{"rule-providers: {" + hidden + ": {type: file, behavior: domain, format: mrs}}\n", "list_mrs"},
		{"rule-providers: {" + hidden + ": {type: file, behavior: classical}}\n", "list_classical"},
		{"rule-providers: {" + hidden + ": {type: http, behavior: domain, url: 'http://example.invalid/" + hidden + "'}}\n", "list_origin"},
		{"rule-providers: {" + hidden + ": {type: file, behavior: domain, path: './file.yaml'}}\n", "list_file_or_size"},
	} {
		policy, err := parsePolicyWithLists([]byte(tc.header+common), func(string) ([]byte, error) { return nil, errors.New(hidden) }, true)
		code, pos, total := NikkiRouteDiagnostic(err)
		if policy != nil || !errors.Is(err, ErrNikkiRules104) || code != tc.want || pos != 2 || total != 3 || strings.Contains(err.Error(), hidden) {
			t.Errorf("unexpected diagnostic %q for %s (%d/%d)", code, tc.want, pos, total)
		}
	}
	if reason, index, total := NikkiRouteDiagnostic(errors.New(hidden)); reason != "" || index != 0 || total != 0 {
		t.Fatal("foreign error leaked")
	}
	issue := routeConversionError(&NikkiRuleError{Index: 2, Reason: hidden}, 3)
	parent := t.TempDir()
	manualUCIMust(t, os.Chmod(parent, 0700))
	_, err := stageFiles104(parent+"/candidate-routes", nil, backup.Bundle{}, func(string, map[string][]byte, backup.Bundle) (Inventory104, error) {
		return Inventory104{}, errors.Join(errors.New(hidden), issue)
	})
	if code, pos, count := NikkiRouteDiagnostic(err); !errors.Is(err, ErrSnapshot) || !errors.Is(err, ErrNikkiRules104) || code != "invalid_rule" || pos != 2 || count != 3 || strings.Contains(err.Error(), hidden) {
		t.Fatal("staging redaction failed")
	}
	manualUCINotCreated(t, parent+"/candidate-routes")
}

func TestUnresolvedRouteTargetDiagnostic(t *testing.T) {
	for _, tc := range []struct{ group, want string }{
		{"", "target_unknown"},
		{"proxy-groups: [{name: Hidden, type: select, proxies: [One]}]\n", "selector_unverified"},
		{"proxy-groups: [{name: Hidden, type: fallback, proxies: [One], interval: 60}]\n", "fallback_options"},
		{"proxy-groups: [{name: Hidden, type: url-test, proxies: [One]}]\n", "group_url_test"},
		{"proxy-groups: [{name: Hidden, type: fallback, proxies: [Hidden]}]\n", "group_cycle"},
	} {
		policy, err := parsePolicyWithLists([]byte("mode: rule\n"+tc.group+"rules: [\"MATCH,Hidden\"]\n"), nil, true)
		if err != nil {
			t.Fatal(err)
		}
		_, actions, err := policy.resolveChecked(Staged{}, model.Profile{}, nil, func(string) bool { return true })
		if code, pos, total := NikkiRouteDiagnostic(err); actions != nil || !errors.Is(err, ErrNikkiRules104) || code != tc.want || pos != 1 || total != 1 || strings.Contains(err.Error(), "Hidden") {
			t.Errorf("target diagnostic: got %q, want %q", code, tc.want)
		}
	}
}
