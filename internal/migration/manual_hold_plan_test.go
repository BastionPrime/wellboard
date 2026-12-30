package migration

import (
	"slices"
	"strings"
	"testing"
)

func TestManualHoldPlanMatches(t *testing.T) {
	all := []string{"curl", "kmod-dummy", "kmod-nf-socket", "kmod-nft-socket", "yq"}
	if got := manualHoldNames(); !slices.Equal(got, all) {
		t.Fatalf("manualHoldNames() = %v, want %v", got, all)
	}
	const (
		ok      = "OK: 62.9 MiB in 369 packages\n"
		header  = "World updated, but the following packages are not removed due to:\n"
		curl    = "  curl: nikki luci-app-nikki luci-i18n-nikki-ru\n"
		dummy   = "  kmod-dummy: nikki luci-app-nikki\n              luci-i18n-nikki-ru\n"
		nf      = "  kmod-nf-socket: nikki luci-app-nikki\n                  luci-i18n-nikki-ru\n"
		nft     = "  kmod-nft-socket: nikki luci-app-nikki\n                   luci-i18n-nikki-ru\n"
		yq      = "  yq: nikki luci-app-nikki luci-i18n-nikki-ru\n"
		end     = "\n" + ok
		full    = header + nft + curl + dummy + yq + nf + end
		purge   = "(1/1) Purging curl (1-r1)\n"
		install = "(1/1) Installing yq (1-r1)\n"
	)
	pair := []string{"curl", "yq"}
	for _, tc := range []struct {
		name    string
		plan    string
		names   []string
		release bool
		want    bool
	}{
		{"hold all", ok, all, false, true},
		{"hold subset without LF", strings.TrimSuffix(ok, "\n"), pair, false, true},
		{"release all reordered", full, all, true, true},
		{"release subset reordered", header + yq + curl + end, pair, true, true},
		{"release wrapped", header + dummy + end, all[1:2], true, true},
		{"release unwrapped", header + "  kmod-dummy: nikki luci-app-nikki luci-i18n-nikki-ru\n" + end, all[1:2], true, true},
		{"empty names", ok, nil, false, false},
		{"unsorted names", ok, []string{"yq", "curl"}, false, false},
		{"duplicate names", ok, []string{"curl", "curl"}, false, false},
		{"foreign name", ok, []string{"flock"}, false, false},
		{"empty plan", "", all, false, false},
		{"empty summary", "OK: \n", all, false, false},
		{"wrong prefix", "OK:done\n", all, false, false},
		{"extra LF", ok + "\n", all, false, false},
		{"duplicate summary", ok + ok, all, false, false},
		{"hold release output", full, all, false, false},
		{"hold purging", purge + ok, all, false, false},
		{"hold installing", install + ok, all, false, false},
		{"release only OK", ok, all, true, false},
		{"release wrong header", "World updated\n" + curl + end, all[:1], true, false},
		{"release missing name", header + curl + end, pair, true, false},
		{"release extra name", full, pair, true, false},
		{"release repeated name", header + curl + curl + end, pair, true, false},
		{"release wrong name", header + yq + end, all[:1], true, false},
		{"release bad indent", header + " " + curl + end, all[:1], true, false},
		{"release bad alignment", header + strings.Replace(dummy, "\n ", "\n", 1) + end, all[1:2], true, false},
		{"release missing dependency", strings.Replace(full, " nikki", "", 1), all, true, false},
		{"release repeated dependency", strings.Replace(full, " nikki", " nikki nikki", 1), all, true, false},
		{"release unexpected dependency", strings.Replace(full, " nikki", " nikki flock", 1), all, true, false},
		{"release missing separator", header + curl + ok, all[:1], true, false},
		{"release extra separator", header + curl + "\n" + end, all[:1], true, false},
		{"release missing LF", strings.TrimSuffix(full, "\n"), all, true, false},
		{"release purging", header + curl + purge + yq + end, pair, true, false},
		{"release installing", install + full, all, true, false},
		{"release trailing operation", full + purge, all, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := manualHoldPlanMatches([]byte(tc.plan), tc.names, tc.release); got != tc.want {
				t.Fatalf("manualHoldPlanMatches(%q, %v, %t) = %t, want %t", tc.plan, tc.names, tc.release, got, tc.want)
			}
		})
	}
}
