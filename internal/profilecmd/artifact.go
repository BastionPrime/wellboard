package profilecmd

import (
	"context"
	"encoding/json"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/metacubex/mihomo/component/geodata"
	"github.com/wellboard/wellboard/internal/convert"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/routing"
	"github.com/wellboard/wellboard/internal/sources"
)

type route struct {
	ID          string   `json:"rule_id"`
	Name        string   `json:"rule_name"`
	Primary     string   `json:"primary_server"`
	Fallback    []string `json:"fallback,omitempty"`
	HealthCheck string   `json:"health_check,omitempty"`
}
type binding struct {
	WAN       string `json:"wan"`
	Interface string `json:"interface"`
	ExpiresAt int64  `json:"expires_at,omitempty"`
}
type coreArtifact struct {
	Geo      *geodata.Snapshot     `json:"geo,omitempty"`
	Rules    []string              `json:"rules"`
	Routes   []route               `json:"wellboard-routes"`
	Devices  map[netip.Addr]string `json:"devices"`
	Proxies  []map[string]any      `json:"proxies"`
	Bindings map[string]binding    `json:"bindings"`
}

var wanNamePattern = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,14}$`)

type networkSite struct {
	WAN1 struct {
		Network string `json:"network"`
	} `json:"wan1"`
	WAN2 struct {
		Network string `json:"network"`
	} `json:"wan2"`
}

// wanSlot maps a profile binding to the core WAN slot. Profiles from OpenWrt
// name channels by UCI network (wan/wanb); the operator local site file
// assigns them to the wan1/wan2 slots. Legacy profiles that name the slot
// directly keep working without a site file.
func wanSlot(w model.WanBinding) (string, bool) {
	path := os.Getenv("WB_SITE")
	if path == "" {
		path = "/etc/wellboard/network-site.json"
	}
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		if w.ID == "wan1" || w.ID == "wan2" {
			return w.ID, true
		}
		if w.Interface == "wan1" || w.Interface == "wan2" {
			return w.Interface, true
		}
	}
	if err != nil {
		return "", false
	}
	var site networkSite
	if json.Unmarshal(raw, &site) != nil {
		return "", false
	}
	first, second := site.WAN1.Network, site.WAN2.Network
	if !wanNamePattern.MatchString(first) || !wanNamePattern.MatchString(second) || first == second {
		return "", false
	}
	switch w.ID {
	case first:
		return "wan1", true
	case second:
		return "wan2", true
	}
	return "", false
}

func proxySpec(p model.Profile, s model.ProfileServer, data []byte) (map[string]any, binding, error) {
	var v map[string]any
	bad := model.ErrProfile
	if !model.StrictJSON(data, &v) || v["type"] != s.Type || !model.ManagedProtocol(s.Type) {
		return nil, binding{}, bad
	}
	for _, key := range []string{"dialer-proxy", "interface-name", "routing-mark", "certificate", "private-key"} {
		if _, ok := v[key]; ok {
			return nil, binding{}, bad
		}
	}
	if name, ok := v["name"]; ok && name != s.ID {
		return nil, binding{}, bad
	}
	switch strings.ToUpper(s.ID) {
	case "DIRECT", "REJECT", "REJECT-DROP", "PASS", "GLOBAL", "COMPATIBLE":
		return nil, binding{}, bad
	}
	v["name"] = s.ID
	host, _ := v["server"].(string)
	if _, numeric := v["port"].(float64); !numeric || convert.Validate(v) != nil {
		return nil, binding{}, bad
	}
	if s.WanBindingID == "" {
		return v, binding{WAN: "AUTO"}, nil
	}
	for _, w := range p.WanBindings {
		if w.ID == s.WanBindingID {
			wan, ok := wanSlot(w)
			ip, err := netip.ParseAddr(host)
			if !ok || !wanNamePattern.MatchString(w.Interface) || err != nil || !ip.IsGlobalUnicast() || ip.Zone() != "" {
				return nil, binding{}, bad
			}
			if other, ok := v["ip"]; s.Type == "tuic" && ok && other != host {
				return nil, binding{}, bad
			}
			opts, _ := v["xhttp-opts"].(map[string]any)
			down, _ := opts["download-settings"].(map[string]any)
			if other, ok := down["server"]; ok && other != host {
				return nil, binding{}, bad
			}
			return v, binding{WAN: wan, Interface: w.Interface}, nil
		}
	}
	return nil, binding{}, bad
}

func targets(c routing.CompileResult) map[string]bool {
	used := map[string]bool{}
	for _, line := range c.CoreConfig.Rules {
		target := line[strings.LastIndexByte(line, ',')+1:]
		if target != "REJECT" && target != "DIRECT" {
			used[target] = true
		}
	}
	for _, chain := range c.CoreConfig.Fallback {
		for _, name := range chain {
			if name != "DIRECT" {
				used[name] = true
			}
		}
	}
	return used
}

func (h helper) pinProxies(p model.Profile, pins map[string]string, used map[string]bool) error {
	for _, s := range p.Servers {
		if !used[s.ID] || s.Missing || s.Disabled || !model.ManagedProtocol(s.Type) {
			continue
		}
		if s.SecretRef == "" {
			return model.ErrProfile
		}
		if err := os.MkdirAll(h.vault, 0700); err != nil {
			return err
		}
		loader := sources.Loader{Dir: h.vault, Validate: func(_ context.Context, _, path string) error {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			_, _, err = proxySpec(p, s, data)
			return err
		}}
		src := sources.Source{ID: s.ID, Format: "proxy", MaxDownload: listLimit, MaxExpanded: listLimit, Local: func() (io.ReadCloser, error) {
			return regular(filepath.Join(h.current, "proxies", s.SecretRef))
		}}
		v, err := loader.Stage(context.Background(), src, sources.Version{})
		if err != nil {
			return err
		}
		if err = os.Rename(v.Path, filepath.Join(h.vault, v.SHA256)); err != nil {
			os.Remove(v.Path)
			return err
		}
		pins[s.ID] = v.SHA256
	}
	return nil
}

func (h helper) artifact(p model.Profile, c routing.CompileResult, pins map[string]string) ([]byte, error) {
	a := coreArtifact{Rules: c.CoreConfig.Rules, Devices: map[netip.Addr]string{}, Proxies: []map[string]any{}, Bindings: map[string]binding{}}
	used := targets(c)
	deadlines := make(map[string]int64)
	for _, sub := range p.Subscriptions {
		if sub.ExpiresAt > 0 {
			deadlines[sub.ID] = sub.ExpiresAt
		}
	}
	for id, d := range c.NetworkPlan.Bindings {
		for _, ip := range d.Addresses {
			a.Devices[ip] = id
		}
	}
	// Older confirmed snapshots pin even unused proxies. Verify those pins
	// without adding the proxies to the new routing table.
	if pins[ipPin] != "" || pins[sitePin] != "" {
		a.Geo = &geodata.Snapshot{IP: pins[ipPin], Site: pins[sitePin]}
	}
	known := len(p.RuleSources)
	for _, key := range []string{ipPin, sitePin} {
		if _, ok := pins[key]; ok {
			known++
		}
	}
	for _, s := range p.Servers {
		if s.Missing || s.Disabled || !model.ManagedProtocol(s.Type) {
			continue
		}
		pin, ok := pins[s.ID]
		if !ok {
			continue
		}
		known++
		data, err := h.blob(pin)
		if err != nil {
			return nil, err
		}
		if !used[s.ID] {
			continue
		}
		proxy, b, err := proxySpec(p, s, data)
		if err != nil {
			return nil, err
		}
		a.Proxies = append(a.Proxies, proxy)
		b.ExpiresAt = deadlines[s.SubscriptionID]
		a.Bindings[s.ID] = b
	}
	if len(pins) != known {
		return nil, model.ErrProfile
	}
	names := map[string]string{"default": "default"}
	for _, r := range p.Rules {
		names[r.ID] = r.Name
	}
	for i, line := range a.Rules {
		id := c.RuleMap["core:"+strconv.Itoa(i)]
		target := line[strings.LastIndexByte(line, ',')+1:]
		if target == "DIRECT" || target == "REJECT" {
			target = ""
		} else if a.Bindings[target].WAN == "" {
			return nil, model.ErrProfile
		}
		chain := c.CoreConfig.Fallback[i]
		mode := c.CoreConfig.HealthCheck[i]
		if mode != "" {
			if mode != model.HealthCheckHTTPS204 || target == "" || len(chain) < 1 || len(chain) > 63 {
				return nil, model.ErrProfile
			}
			seen := map[string]bool{target: true}
			for _, name := range chain {
				if name == "DIRECT" || seen[name] {
					return nil, model.ErrProfile
				}
				seen[name] = true
			}
		}
		for _, name := range chain {
			if name != "DIRECT" && a.Bindings[name].WAN == "" {
				return nil, model.ErrProfile
			}
		}
		a.Routes = append(a.Routes, route{ID: id, Name: names[id], Primary: target, Fallback: chain, HealthCheck: mode})
	}
	return json.Marshal(a)
}
