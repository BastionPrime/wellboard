package profilecmd

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/wellboard/wellboard/internal/store"
)

func nikkiFlag104(run firewallRun104, key string) (bool, error) {
	value, err := run("/sbin/uci", "-q", "get", "nikki."+key)
	if err != nil {
		return false, errSetupConflict
	}
	switch strings.TrimSpace(string(value)) {
	case "1", "on", "yes", "true":
		return true, nil
	case "0", "off", "no", "false":
		return false, nil
	default:
		return false, errSetupConflict
	}
}

func nikkiPolicy104(run firewallRun104) (string, error) {
	return inspectNikki104(run, nil)
}

func inspectNikki104(run firewallRun104, lanNames *string) (string, error) {
	const nft = "/usr/sbin/nft"
	changes, err := run("/sbin/uci", "-q", "changes", "nikki")
	if err != nil || len(changes) != 0 {
		return "", errSetupConflict
	}
	core, err := nikkiFlag104(run, "config.core_only")
	if err != nil {
		return "", err
	}
	proxy, err := nikkiFlag104(run, "proxy.enabled")
	if err != nil {
		return "", err
	}
	tables, err := run(nft, "list", "tables")
	if err != nil {
		return "", errSetupConflict
	}
	present := false
	for _, line := range strings.Split(strings.TrimSpace(string(tables)), "\n") {
		f := strings.Fields(line)
		if len(f) != 3 || f[0] != "table" || f[2] == "wellboard" {
			return "", errSetupConflict
		}
		if f[2] == "nikki" {
			if present || f[1] != "inet" {
				return "", errSetupConflict
			}
			present = true
		}
	}
	if core || !proxy {
		if present {
			return "", errSetupConflict
		}
		return "core-only", nil
	}
	if !present {
		return "", errSetupConflict
	}
	lan, err := nikkiFlag104(run, "proxy.lan_proxy")
	if err != nil {
		return "", err
	}
	router, err := nikkiFlag104(run, "proxy.router_proxy")
	if err != nil || !lan && !router {
		return "", errSetupConflict
	}
	raw, err := run(nft, "-s", "-t", "-nn", "-j", "list", "table", "inet", "nikki")
	if err != nil || len(raw) > 2<<20 {
		return "", errSetupConflict
	}
	var result struct {
		NFTables []struct {
			Chain *struct {
				Family, Table, Name, Type, Hook string
				Prio                            *int
			}
			Rule *struct {
				Family, Table, Chain string
				Expr                 json.RawMessage
			}
		} `json:"nftables"`
	}
	if json.Unmarshal(raw, &result) != nil {
		return "", errSetupConflict
	}
	type hook struct {
		kind, point string
		prio        int
	}
	required := map[string]hook{}
	if lan {
		required["dstnat"] = hook{"nat", "prerouting", -99}
		required["mangle_prerouting_lan"] = hook{"filter", "prerouting", -150}
	}
	if router {
		required["nat_output"] = hook{"nat", "output", 0}
		required["mangle_output"] = hook{"route", "output", -150}
	}
	var signature bytes.Buffer
	lanRule, routerRule := false, false
	for _, item := range result.NFTables {
		if c := item.Chain; c != nil {
			if c.Family != "inet" || c.Table != "nikki" {
				return "", errSetupConflict
			}
			if want, ok := required[c.Name]; ok {
				if c.Prio == nil || want != (hook{c.Type, c.Hook, *c.Prio}) {
					return "", errSetupConflict
				}
				delete(required, c.Name)
			}
			if json.NewEncoder(&signature).Encode(c) != nil {
				return "", errSetupConflict
			}
		}
		if r := item.Rule; r != nil {
			if r.Family != "inet" || r.Table != "nikki" || len(r.Expr) == 0 {
				return "", errSetupConflict
			}
			if r.Chain == "dstnat" || r.Chain == "mangle_prerouting_lan" {
				lanRule = lanRule || bytes.Contains(r.Expr, []byte(`"@lan_inbound_device"`))
			}
			if r.Chain == "nat_output" || r.Chain == "mangle_output" {
				routerRule = true
			}
			if json.NewEncoder(&signature).Encode(r) != nil {
				return "", errSetupConflict
			}
		}
	}
	if len(required) != 0 || lan != lanRule || router != routerRule {
		return "", errSetupConflict
	}
	devicesList := "router-only:"
	if lan {
		raw, err = run(nft, "-s", "-nn", "-j", "list", "set", "inet", "nikki", "lan_inbound_device")
		var devices struct {
			NFTables []struct {
				Set *struct {
					Family, Table, Name, Type string
					Elem                      []string
				}
			} `json:"nftables"`
		}
		if err != nil || len(raw) > 65536 || json.Unmarshal(raw, &devices) != nil {
			return "", errSetupConflict
		}
		seen := false
		for _, item := range devices.NFTables {
			s := item.Set
			if s == nil {
				continue
			}
			if seen || s.Family != "inet" || s.Table != "nikki" || s.Name != "lan_inbound_device" || s.Type != "ifname" || len(s.Elem) == 0 {
				return "", errSetupConflict
			}
			seen = true
			for _, dev := range s.Elem {
				if dev == "lo" || !wanNamePattern.MatchString(dev) {
					return "", errSetupConflict
				}
			}
			devicesList = strings.Join(s.Elem, ",")
			if json.NewEncoder(&signature).Encode(s.Elem) != nil {
				return "", errSetupConflict
			}
		}
		if !seen {
			return "", errSetupConflict
		}
	}
	if lanNames != nil {
		*lanNames = devicesList
	}
	return store.Digest(signature.Bytes()), nil
}
