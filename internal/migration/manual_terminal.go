package migration

import (
	"strings"

	"github.com/wellboard/wellboard/internal/model"
)

func (p *nikkiPolicy104) terminalPair(targets map[string]model.RouteAction) (*model.Condition, error) {
	n := len(p.rows)
	if n < 2 || p.rows[n-2].Type != "MATCH" || p.selection == nil || p.projection.SelectedBranches == 0 {
		return nil, nil
	}
	first, last := p.rows[n-2], p.rows[n-1]
	fail := func(code string) (*model.Condition, error) { return nil, routeFailure(code, n-1, n) }
	for _, row := range p.rows[n-2:] {
		if row.Type != "MATCH" || row.Value != "" || row.NoResolve || strings.Count(row.Raw, ",") != 1 || targets[row.Target].Kind != "GROUP" {
			return fail("terminal_pair_shape")
		}
	}
	entries := make(map[string]nikkiSelector104)
	for _, sel := range p.selection.selectors {
		entries[sel.name] = sel
	}
	a, b := entries[first.Target], entries[last.Target]
	pool := entries[a.now]
	if first.Target == last.Target || a.kind != "Selector" || a.explicit != a.now || b.kind != "Selector" || b.explicit != b.now ||
		p.servers[b.now] == nil || !pool.automatic || p.groups[a.now].healthCheck != model.HealthCheckHTTPS204 ||
		targets[first.Target] != targets[a.now] || targets[first.Target] == targets[last.Target] {
		return fail("terminal_pair_selection")
	}
	if !a.udpKnown || !pool.udpKnown || a.udp != pool.udp {
		return fail("terminal_pair_udp_evidence")
	}
	// Mihomo continues matching UDP if the selected adapter lacks UDP.
	// A fixed protocol predicate is equivalent only for a homogeneous pool.
	for _, name := range pool.all {
		supports, ok := terminalUDP(p.servers[name])
		if !ok {
			return fail("terminal_pair_udp_options")
		}
		if supports != a.udp {
			return fail("terminal_pair_udp_mismatch")
		}
	}
	tcp := model.Condition{Op: "protocol", Value: "tcp"}
	if !a.udp {
		if !b.udpKnown || !b.udp {
			return fail("terminal_pair_udp_default")
		}
		p.projection.FirstMatch = "tcp"
		return &tcp, nil
	}
	p.projection.FirstMatch = "tcp_udp"
	return &model.Condition{Op: "OR", Children: []model.Condition{tcp, {Op: "protocol", Value: "udp"}}}, nil
}

func terminalUDP(raw map[string]any) (bool, bool) {
	if _, ok := raw["smux"]; ok {
		return false, false
	}
	switch raw["type"] {
	case "tuic", "hysteria2":
		return true, true
	case "vless", "vmess", "ss", "trojan":
		if value, exists := raw["udp"]; exists {
			udp, ok := value.(bool)
			return udp, ok
		}
		return false, true
	}
	return false, false
}
