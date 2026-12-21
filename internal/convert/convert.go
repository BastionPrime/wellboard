// Package convert turns subscription/share-link payloads (vless://,
// trojan://, ss://, vmess://, hysteria2://, tuic://, …) into mihomo proxy
// dictionaries (initial TZ FR-1.3 / 5.7.2).
//
// Implementation policy (docs/DECISIONS.md C1/C2): this is a THIN WRAPPER
// around github.com/metacubex/mihomo/common/convert.ConvertsV2Ray. WellBoard
// deliberately does NOT reimplement link parsing — the upstream converter
// is the same code mihomo itself uses, so parity with the core is automatic.
//
// LICENSE CAVEAT (docs/DECISIONS.md C2): mihomo is GPL-3.0. Importing its
// code into this MIT project makes the combined binary effectively
// GPL-compatible at best; the license question is recorded in DECISIONS and
// the final call belongs to the project owner. The wrapper is deliberately
// the ONLY file that touches mihomo code, so swapping the implementation
// later (own parser / subprocess / relicensing) is a one-file change.
package convert

import (
	"encoding/base64"
	"fmt"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"github.com/metacubex/mihomo/common/convert"
)

// SupportedSchemes is the share-link set WellBoard accepts for manual
// servers (FR-1.3) and plain/base64 subscription lists (5.7.2). Other upstream schemes are excluded.
var SupportedSchemes = []string{
	"vless", "trojan", "ss", "vmess", "hysteria2", "hy2", "tuic",
}

// ErrEmpty is returned when the input contains no share links at all.
var ErrEmpty = fmt.Errorf("convert: no share links found in input")

// ErrUnknownFormat is returned when the converter rejects the payload.
var ErrUnknownFormat = fmt.Errorf("convert: unknown subscription format")

// Links converts one or more share-link lines into mihomo proxy maps.
// Input may be a plain newline-separated list of links or a whole-payload
// base64 blob. Non-link lines
// are skipped in manual mode only.
//
// Ports and other numeric fields come back as strings/JSON-decoded
// values; the generator normalizes them before YAML emission (G3).
func Links(body []byte) ([]map[string]any, error) { return links(body, false) }

// StrictLinks rejects partial conversions on subscription refresh.
func StrictLinks(body []byte) ([]map[string]any, error) { return links(body, true) }
func links(body []byte, strict bool) (out []map[string]any, err error) {
	// The upstream parser uses unchecked assertions on untrusted VMess JSON.
	defer func() {
		if recover() != nil {
			out = nil
			err = ErrUnknownFormat
		}
	}()
	text := strings.TrimSpace(string(trimUTF8BOM(body)))
	if !strings.Contains(text, "://") {
		for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
			if data, e := enc.DecodeString(text); e == nil {
				text = string(trimUTF8BOM(data))
				break
			}
		}
	}
	var lines []string
	for i, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if !IsLinkLine(line) {
			if strict {
				return nil, fmt.Errorf("line %d: unsupported link", i+1)
			}
			continue
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return nil, ErrEmpty
	}
	out, err = convert.ConvertsV2Ray([]byte(strings.Join(lines, "\n")))
	if err != nil || len(out) != len(lines) {
		return nil, ErrUnknownFormat
	}
	for i, p := range out {
		if p["type"] == "hysteria2" {
			if pw, ok := p["password"].(string); ok {
				decoded, e := url.PathUnescape(pw)
				if e != nil {
					return nil, ErrUnknownFormat
				}
				p["password"] = decoded
			}
		}
		if p["port"] == "" && (p["type"] == "trojan" || p["type"] == "tuic") {
			u, e := url.Parse(lines[i])
			if e != nil || strings.HasSuffix(u.Host, ":") || u.Hostname() != p["server"] {
				return nil, ErrUnknownFormat
			}
			p["port"] = "443"
		}
		if p["name"] == "" {
			p["name"] = fmt.Sprintf("%s-%d", p["server"], i+1)
		}
		if e := Validate(p); e != nil {
			return nil, fmt.Errorf("link %d: %w", i+1, e)
		}
	}
	return out, nil
}

func Validate(p map[string]any) error {
	str := func(k string) string { s, _ := p[k].(string); return strings.TrimSpace(s) }
	port, e := strconv.ParseUint(fmt.Sprint(p["port"]), 10, 16)
	host := str("server")
	if e != nil || port == 0 || host == "" || host != p["server"] || str("name") == "" || str("type") == "" {
		return fmt.Errorf("invalid proxy endpoint or name")
	}
	if _, e := netip.ParseAddr(host); e != nil {
		if len(host) > 253 || strings.Trim(host, "0123456789.") == "" {
			return fmt.Errorf("invalid address")
		}
		for _, label := range strings.Split(strings.TrimSuffix(host, "."), ".") {
			if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
				return fmt.Errorf("invalid hostname")
			}
			for _, c := range strings.ToLower(label) {
				if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
					return fmt.Errorf("invalid hostname")
				}
			}
		}
	}
	missing := false
	switch str("type") {
	case "vless", "vmess":
		missing = str("uuid") == ""
	case "trojan", "hysteria2":
		missing = str("password") == ""
	case "ss":
		missing = str("cipher") == "" || str("password") == ""
	case "tuic":
		missing = str("token") == "" && (str("uuid") == "" || str("password") == "")
	default:
		return fmt.Errorf("unsupported protocol")
	}
	if missing {
		return fmt.Errorf("missing authentication")
	}
	return nil
}

// IsLinkLine reports whether a single line looks like a supported share
// link (scheme://). Used to pick between list parsing and YAML parsing of
// a subscription body (5.7.2).
func IsLinkLine(line string) bool {
	s, _, found := strings.Cut(strings.TrimSpace(line), "://")
	if !found {
		return false
	}
	s = strings.ToLower(s)
	for _, sup := range SupportedSchemes {
		if s == sup || strings.HasPrefix(s, sup+"+") {
			return true
		}
	}
	return false
}

// trimUTF8BOM removes a UTF-8 byte-order mark from the payload.
func trimUTF8BOM(b []byte) []byte {
	if len(b) >= 3 && b[0] == 0xEF && b[1] == 0xBB && b[2] == 0xBF {
		return b[3:]
	}
	return b
}
