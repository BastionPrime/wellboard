package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/metacubex/mihomo/component/geodata"
	"io"
	"net/netip"
	"regexp"

	"github.com/metacubex/mihomo/adapter"
	"github.com/metacubex/mihomo/adapter/outbound"
	C "github.com/metacubex/mihomo/constant"
)

type CoreConfig struct {
	ProfileID string   `json:"profile_id"`
	Revision  uint64   `json:"revision"`
	ConfigRef string   `json:"config_ref"`
	SHA256    string   `json:"sha256"`
	RuleIDs   []string `json:"rule_ids"`
	SocketRef string   `json:"socket_ref"`
}

var idPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)
var invalid = errors.New("invalid core artifact")

// Check keys before decoding: encoding/json otherwise accepts duplicate and case-folded keys.
func checkValue(d *json.Decoder, depth int) error {
	if depth > 16 {
		return invalid
	}
	t, err := d.Token()
	if err != nil || t == nil {
		return invalid
	}
	if t != json.Delim('{') && t != json.Delim('[') {
		return nil
	}
	keys := map[string]bool{}
	for d.More() {
		if t == json.Delim('{') {
			k, e := d.Token()
			key, ok := k.(string)
			if e != nil || !ok || keys[key] {
				return invalid
			}
			keys[key] = true
		}
		if err := checkValue(d, depth+1); err != nil {
			return err
		}
	}
	_, err = d.Token()
	return err
}
func strictJSON(b []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(b))
	if checkValue(d, 0) != nil {
		return invalid
	}
	if _, err := d.Token(); err != io.EOF {
		return invalid
	}
	d = json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	return d.Decode(v)
}
func DecodeManifest(b []byte) (CoreConfig, error) {
	var m CoreConfig
	var keys map[string]json.RawMessage
	if strictJSON(b, &m) != nil || json.Unmarshal(b, &keys) != nil || len(keys) != 6 || m.Revision == 0 || m.Revision > 9007199254740991 || m.RuleIDs == nil || !idPattern.MatchString(m.ProfileID) || !idPattern.MatchString(m.ConfigRef) || !idPattern.MatchString(m.SocketRef) || !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(m.SHA256) {
		return m, invalid
	}
	for _, k := range []string{"profile_id", "revision", "config_ref", "sha256", "rule_ids", "socket_ref"} {
		if keys[k] == nil {
			return m, invalid
		}
	}
	for _, id := range m.RuleIDs {
		if !idPattern.MatchString(id) {
			return m, invalid
		}
	}
	return m, nil
}

type binding struct {
	WAN       string `json:"wan"`
	Interface string `json:"interface"`
	ExpiresAt int64  `json:"expires_at,omitempty"`
}
type managedRoute struct {
	C.RouteInfo
	Fallback    []string        `json:"fallback,omitempty"`
	HealthCheck json.RawMessage `json:"health_check,omitempty"`
}

type artifact struct {
	Geo      *geodata.Snapshot     `json:"geo,omitempty"`
	Rules    []string              `json:"rules"`
	Routes   []managedRoute        `json:"wellboard-routes"`
	Devices  map[netip.Addr]string `json:"devices"`
	Proxies  []map[string]any      `json:"proxies"`
	Bindings map[string]binding    `json:"bindings"`
}

const ownMark = 0x20000

var ifacePattern = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,14}$`)

func (b binding) apply(p map[string]any) error {
	mark := ownMark
	switch b.WAN {
	case "AUTO":
		if b.Interface != "" {
			return invalid
		}
	case "wan1", "wan2":
		if !ifacePattern.MatchString(b.Interface) {
			return invalid
		}
		if b.WAN == "wan1" {
			mark |= 0x40000
		} else {
			mark |= 0x80000
		}
		// PIN has no cross-WAN bootstrap DNS exception.
		host, _ := p["server"].(string)
		if other, ok := p["ip"]; p["type"] == "tuic" && ok && other != host {
			return invalid
		}
		ip, e := netip.ParseAddr(host)
		if e != nil || !ip.IsGlobalUnicast() || ip.Zone() != "" {
			return invalid
		}
		if opts, ok := p["xhttp-opts"].(map[string]any); ok {
			if download, ok := opts["download-settings"].(map[string]any); ok {
				if other, ok := download["server"]; ok && other != host {
					return invalid
				}
			}
		}
	default:
		return invalid
	}
	p["interface-name"] = b.Interface
	p["routing-mark"] = mark
	return nil
}

func managedEndpoint(p map[string]any) bool {
	nonempty := func(k string) bool { s, _ := p[k].(string); return s != "" }
	port, _ := p["port"].(float64)
	if !nonempty("server") || port < 1 || port > 65535 || port != float64(int(port)) {
		return false
	}
	for _, k := range []string{"private-key", "certificate", "interface-name", "routing-mark", "dialer-proxy"} {
		if _, set := p[k]; set {
			return false
		}
	}
	switch p["type"] {
	case "vless", "vmess":
		return nonempty("uuid")
	case "hysteria2", "trojan":
		return nonempty("password")
	case "ss":
		return nonempty("cipher") && nonempty("password")
	case "tuic":
		return nonempty("token") || nonempty("uuid") && nonempty("password")
	}
	return false
}

// Managed rules retain their own matchers. Rebuild the shared parser cache
// once per candidate, never during a live routing decision.
func (m CoreConfig) Compile(data []byte) (*Config, error) {
	return m.compileWithVault(data, "/etc/wellboard/profiles")
}

func (m CoreConfig) compileWithVault(data []byte, root string) (*Config, error) {
	var a artifact
	if fmt.Sprintf("%x", sha256.Sum256(data)) != m.SHA256 || strictJSON(data, &a) != nil || len(a.Rules) == 0 || len(a.Rules) != len(m.RuleIDs) || len(a.Routes) != len(a.Rules) || len(a.Proxies) != len(a.Bindings) {
		return nil, invalid
	}
	for ip, id := range a.Devices {
		if !ip.IsValid() || ip.Is4In6() || !idPattern.MatchString(id) {
			return nil, invalid
		}
	}
	for _, p := range a.Proxies {
		name, _ := p["name"].(string)
		if !idPattern.MatchString(name) || name == "GLOBAL" || !managedEndpoint(p) || !managedXHTTP(p) || a.Bindings[name].apply(p) != nil {
			return nil, invalid
		}
	}
	cfg := &Config{}
	var err error
	cfg.Proxies, cfg.Providers, err = parseProxies(&RawConfig{Proxy: a.Proxies})
	if err != nil {
		return nil, invalid
	}
	var deadlines map[string]int64
	for name, b := range a.Bindings {
		if b.ExpiresAt < 0 || b.ExpiresAt > 253402300799 {
			return nil, invalid
		}
		if b.ExpiresAt > 0 {
			if deadlines == nil {
				deadlines = make(map[string]int64)
			}
			deadlines[name] = b.ExpiresAt
		}
		proxy := cfg.Proxies[name]
		if proxy == nil {
			return nil, invalid
		}
		info := proxy.ProxyInfo()
		if info.Interface != b.Interface || info.RoutingMark != map[string]int{"AUTO": ownMark, "wan1": 0x60000, "wan2": 0xa0000}[b.WAN] || info.DialerProxy != "" {
			return nil, invalid
		}
	}
	cfg.Proxies["DIRECT"] = adapter.NewProxy(outbound.NewDirectWithOption(outbound.DirectOption{Name: "DIRECT", BasicOption: outbound.BasicOption{RoutingMark: ownMark}}))
	if a.Geo != nil && !C.Path.ManagedGeo() {
		return nil, invalid
	}
	if C.Path.ManagedGeo() {
		finish, e := geodata.BeginSnapshot(root, a.Geo)
		if e != nil {
			return nil, e
		}
		defer finish()
	}
	cfg.Rules, err = parseRules(a.Rules, cfg.Proxies, nil, nil, "rules")
	if err != nil || cfg.Rules[len(cfg.Rules)-1].RuleType() != C.MATCH {
		return nil, invalid
	}
	for i, r := range cfg.Rules {
		route := a.Routes[i]
		target := r.Adapter()
		if route.ID != m.RuleIDs[i] || (route.Primary != "" && a.Bindings[route.Primary].WAN == "") || (target != "DIRECT" && target != "REJECT" && a.Bindings[target].WAN == "") {
			return nil, invalid
		}
		route.Revision = m.Revision
		route.Devices = a.Devices
		cr := &C.CompiledRule{ExpiresAt: deadlines, ArtifactSHA256: m.SHA256, RuleWrapper: r.(C.RuleWrapper), RouteInfo: route.RouteInfo}
		if route.HealthCheck != nil {
			var mode string
			if json.Unmarshal(route.HealthCheck, &mode) != nil || mode != "https_204_60s" ||
				len(route.Fallback) < 1 || len(route.Fallback) > 63 || target == "DIRECT" || target == "REJECT" {
				return nil, invalid
			}
			cr.HealthCheck204 = true
		}
		if len(route.Fallback) > 0 {
			if route.Primary != target || a.Bindings[target].WAN == "" {
				return nil, invalid
			}
			seen := map[string]bool{target: true}
			for j, name := range route.Fallback {
				if seen[name] || cfg.Proxies[name] == nil {
					return nil, invalid
				}
				if cr.HealthCheck204 && (name == "DIRECT" || name == "REJECT") {
					return nil, invalid
				}
				if name == "DIRECT" {
					if j != len(route.Fallback)-1 {
						return nil, invalid
					}
				} else if a.Bindings[name].WAN == "" {
					return nil, invalid
				}
				seen[name] = true
				cr.Fallback = append(cr.Fallback, cfg.Proxies[name])
			}
		}
		cfg.Rules[i] = cr
	}
	return cfg, nil
}
