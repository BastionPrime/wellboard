package main

import (
	"context"
	"encoding/json"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/routing"
	"github.com/wellboard/wellboard/internal/sources"
)

type route struct {
	ID      string `json:"rule_id"`
	Name    string `json:"rule_name"`
	Primary string `json:"primary_server"`
}
type binding struct {
	WAN       string `json:"wan"`
	Interface string `json:"interface"`
}
type coreArtifact struct {
	Rules    []string              `json:"rules"`
	Routes   []route               `json:"wellboard-routes"`
	Devices  map[netip.Addr]string `json:"devices"`
	Proxies  []map[string]any      `json:"proxies"`
	Bindings map[string]binding    `json:"bindings"`
}

func proxySpec(p model.Profile, s model.ProfileServer, data []byte) (map[string]any, binding, error) {
	var v map[string]any
	bad := model.ErrProfile
	if !model.StrictJSON(data, &v) || v["type"] != s.Type || (s.Type != "vless" && s.Type != "hysteria2") {
		return nil, binding{}, bad
	}
	for _, key := range []string{"dialer-proxy", "interface-name", "routing-mark"} {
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
	port, _ := v["port"].(float64)
	auth := "uuid"
	if s.Type == "hysteria2" {
		auth = "password"
	}
	value, _ := v[auth].(string)
	if host == "" || value == "" || port < 1 || port > 65535 || port != float64(int(port)) {
		return nil, binding{}, bad
	}
	if s.WanBindingID == "" {
		return v, binding{WAN: "AUTO"}, nil
	}
	for _, w := range p.WanBindings {
		if w.ID == s.WanBindingID {
			wan := w.Interface
			if w.ID == "wan1" || w.ID == "wan2" {
				wan = w.ID
			}
			ip, err := netip.ParseAddr(host)
			if (wan != "wan1" && wan != "wan2") || len(w.Interface) > 15 || err != nil || !ip.IsGlobalUnicast() || ip.Zone() != "" {
				return nil, binding{}, bad
			}
			opts, _ := v["xhttp-opts"].(map[string]any)
			down, _ := opts["download-settings"].(map[string]any)
			if other, ok := down["server"]; ok && other != host {
				return nil, binding{}, bad
			}
			return v, binding{wan, w.Interface}, nil
		}
	}
	return nil, binding{}, bad
}

// Server IDs and rule source IDs share the profile's unique ID namespace.
func (h helper) pinProxies(p model.Profile, pins map[string]string) error {
	if _, err := os.Stat(filepath.Join(h.current, "proxies")); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	for _, s := range p.Servers {
		if s.Disabled || (s.Type != "vless" && s.Type != "hysteria2") {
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
	for id, d := range c.NetworkPlan.Bindings {
		for _, ip := range d.Addresses {
			a.Devices[ip] = id
		}
	}
	for _, s := range p.Servers {
		if s.Disabled || (s.Type != "vless" && s.Type != "hysteria2") {
			continue
		}
		if len(pins) == len(p.RuleSources) {
			continue
		}
		data, err := h.blob(pins[s.ID])
		if err != nil {
			return nil, err
		}
		proxy, b, err := proxySpec(p, s, data)
		if err != nil {
			return nil, err
		}
		a.Proxies = append(a.Proxies, proxy)
		a.Bindings[s.ID] = b
	}
	if len(pins) != len(p.RuleSources)+len(a.Proxies) {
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
			// Preserve the WB-04 IR for legacy targets unsupported by CoreControl.
			if len(a.Proxies) == 0 {
				return json.Marshal(c.CoreConfig)
			}
			return nil, model.ErrProfile
		}
		a.Routes = append(a.Routes, route{id, names[id], target})
	}
	return json.Marshal(a)
}
