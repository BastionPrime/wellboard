package profilecmd

import (
	"encoding/json"
	"fmt"
	"github.com/wellboard/wellboard/internal/model"
	"gopkg.in/yaml.v3"
	"io"
	"net/netip"
	"os"
	"regexp"
)

func transport(in io.Reader, out io.Writer, profile, level, upstream string) error {
	var p struct {
		Port, DNS, Redirect uint16
		IPv6                bool
	}
	if json.NewDecoder(in).Decode(&p) != nil || p.Port < 1024 || !regexp.MustCompile(`^(silent|error|warning|info|debug)$`).MatchString(level) {
		return model.ErrProfile
	}
	cfg := map[string]any{"mode": "rule", "log-level": level, "ipv6": p.IPv6, "allow-lan": true, "tproxy-port": p.Port, "external-controller-unix": "/var/run/wellboard/core.sock", "rules": []string{"MATCH,REJECT"}}
	if profile == "" {
		cfg["geodata-mode"] = true
		cfg["geo-auto-update"] = false
		// Classify transparent traffic without redirecting it to a host supplied by the client.
		cfg["sniffer"] = map[string]any{
			"enable": true, "parse-pure-ip": true, "force-dns-mapping": false, "override-destination": false,
			"sniff": map[string]any{
				"HTTP": map[string]any{"ports": []string{"80", "8000", "8080", "8888"}},
				"TLS":  map[string]any{"ports": []string{"443", "8443"}},
			},
		}
	}
	if p.Redirect != 0 {
		cfg["redir-port"] = p.Redirect
	}
	if p.DNS != 0 {
		addr, err := netip.ParseAddr(upstream)
		if err != nil || !addr.IsGlobalUnicast() || addr.Zone() != "" {
			return model.ErrProfile
		}
		dns := map[string]any{"enable": true, "ipv6": p.IPv6, "listen": fmt.Sprintf(":%d", p.DNS), "enhanced-mode": "redir-host", "nameserver": []string{upstream}}
		if profile == "" {
			// A shared origin IP cannot identify the requested domain on parallel connections.
			dns["enhanced-mode"] = "fake-ip"
			dns["fake-ip-range"] = "198.18.0.1/16"
			if p.IPv6 {
				dns["fake-ip-range6"] = "fdfe:dcba:9876::1/64"
			}
		}
		cfg["dns"] = dns
	}
	if profile != "" {
		if !regexp.MustCompile(`^[a-zA-Z0-9_.-]+$`).MatchString(profile) {
			return model.ErrProfile
		}
		b, err := os.ReadFile("/etc/wellboard/yaml/" + profile + ".yaml")
		if err != nil {
			return err
		}
		var doc map[string]any
		if yaml.Unmarshal(b, &doc) != nil || doc["rules"] == nil {
			return model.ErrProfile
		}
		for _, key := range []string{"rules", "rule-providers", "proxies", "proxy-groups"} {
			if v, ok := doc[key]; ok {
				cfg[key] = v
			}
		}
	}
	return json.NewEncoder(out).Encode(cfg)
}
