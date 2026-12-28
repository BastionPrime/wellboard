package migration

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/wellboard/wellboard/internal/generator"
)

// A diagnostic contains no group names, member names, URLs or provider-defined keys.
type FallbackInfo struct {
	Members       int    `json:"members"`
	Servers       int    `json:"servers"`
	Selectors     int    `json:"selectors"`
	Nested        int    `json:"nested"`
	Direct        int    `json:"direct"`
	Reject        int    `json:"reject"`
	Other         int    `json:"other"`
	Terminal      string `json:"terminal"`
	Service       bool   `json:"service"`
	Probe         string `json:"probe"`
	Interval      int    `json:"interval"`
	Timeout       int    `json:"timeout"`
	Lazy          string `json:"lazy"`
	Expected      string `json:"expected"`
	Failures      int    `json:"failures"`
	Unknown       int    `json:"unknown"`
	Live          string `json:"live"`
	Fixed         bool   `json:"fixed"`
	Active        int    `json:"active"`
	References    int    `json:"references"`
	BlockedGroups int    `json:"blocked_groups"`
	OtherSkipped  int    `json:"other_skipped"`
}

type fallbackEvidence struct {
	members []string
	info    FallbackInfo
}

func NikkiFallbackDiagnostic(err error) *FallbackInfo {
	var detail *routeIssue
	if !errors.As(err, &detail) || detail == nil || detail.category != "fallback_options" || detail.fallback == nil {
		return nil
	}
	copy := *detail.fallback
	return &copy
}

func fallbackInteger(value any, max int) int {
	if n, ok := value.(int); ok && n >= 0 && n <= max {
		return n
	}
	return -2
}

func fallbackProbeClass(value any) string {
	s, ok := value.(string)
	switch {
	case !ok:
		return "invalid"
	case s == generator.HealthCheckURL:
		return "standard"
	case s == "http://www.gstatic.com/generate_204":
		return "legacy"
	case s == "https://cp.cloudflare.com/generate_204":
		return "cloudflare"
	case strings.HasPrefix(s, "https://"):
		return "other_https"
	case strings.HasPrefix(s, "http://"):
		return "other_http"
	default:
		return "other"
	}
}

func describeFallback(name string, members []string, options map[string]any) *fallbackEvidence {
	x := FallbackInfo{Service: strings.HasPrefix(name, generator.ServiceGroupPrefix), Members: len(members), Terminal: "ordinary", Probe: "implicit", Interval: -1, Timeout: -1, Lazy: "implicit", Expected: "implicit", Failures: -1, Live: "unknown"}
	if len(members) > 0 {
		switch members[len(members)-1] {
		case "DIRECT":
			x.Terminal = "direct"
		case "REJECT":
			x.Terminal = "reject"
		}
	}
	for key, value := range options {
		switch key {
		case "hidden", "icon":
		case "url":
			x.Probe = fallbackProbeClass(value)
		case "interval":
			x.Interval = fallbackInteger(value, 86400)
		case "timeout":
			x.Timeout = fallbackInteger(value, 120000)
		case "max-failed-times":
			x.Failures = fallbackInteger(value, 1000)
		case "lazy":
			x.Lazy = "invalid"
			if lazy, ok := value.(bool); ok {
				if lazy {
					x.Lazy = "yes"
				} else {
					x.Lazy = "no"
				}
			}
		case "expected-status":
			switch value {
			case "*", "":
				x.Expected = "any"
			case "204", 204:
				x.Expected = "no_content"
			case "200", 200:
				x.Expected = "ok"
			default:
				x.Expected = "other"
			}
		default:
			x.Unknown++
		}
	}
	return &fallbackEvidence{members: slices.Clone(members), info: x}
}

func (policy *nikkiPolicy104) fallbackFailure(name string, pos int) error {
	issue := &routeIssue{category: "fallback_options", index: pos, total: len(policy.rows)}
	f := policy.rejectedFallbacks[name]
	if f == nil {
		return issue
	}
	x := f.info
	for _, member := range f.members {
		switch {
		case member == "DIRECT":
			x.Direct++
		case member == "REJECT":
			x.Reject++
		case policy.servers[member] != nil:
			x.Servers++
		case policy.groups[member].strategy == "select":
			x.Selectors++
		case policy.groups[member].strategy == "fallback" || policy.rejectedFallbacks[member] != nil:
			x.Nested++
		default:
			x.Other++
		}
	}
	for _, row := range policy.rows {
		if row.Target == name {
			x.References++
		}
	}
	x.BlockedGroups = len(policy.rejectedFallbacks)
	x.OtherSkipped = len(policy.skipped) - x.BlockedGroups
	issue.fallback = &x
	return issue
}

// This is observational only: an API response cannot enable a rejected policy.
func observeFallbacks(raw []byte, rejected map[string]*fallbackEvidence) {
	if len(rejected) == 0 {
		return
	}
	outer, ok := selectorFields(raw)
	var rows []json.RawMessage
	if !ok || json.Unmarshal(outer["proxies"], &rows) != nil || len(rows) > 4096 {
		return
	}
	for _, row := range rows {
		fields, ok := selectorFields(row)
		var name, kind, now, fixed string
		var all []string
		if !ok || json.Unmarshal(fields["name"], &name) != nil {
			continue
		}
		f := rejected[name]
		if f == nil {
			continue
		}
		if f.info.Live != "unknown" {
			f.info.Live = "ambiguous"
			continue
		}
		f.info.Live = "mismatch"
		if json.Unmarshal(fields["type"], &kind) != nil || kind != "Fallback" || json.Unmarshal(fields["all"], &all) != nil || !slices.Equal(all, f.members) || json.Unmarshal(fields["now"], &now) != nil || now == "" || !slices.Contains(all, now) || json.Unmarshal(fields["fixed"], &fixed) != nil {
			continue
		}
		f.info.Live = "matched"
		f.info.Fixed = fixed != ""
		f.info.Active = slices.Index(all, now) + 1
	}
}
