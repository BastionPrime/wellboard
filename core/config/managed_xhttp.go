package config

import "strconv"

// XHTTP ranges accept decimal strings or integers in YAML. The generic
// decoder otherwise formats integer-valued JSON floats in scientific notation.
func managedXHTTP(p map[string]any) bool {
	if p["type"] != "vless" || p["network"] != "xhttp" {
		return true
	}
	opts, _ := p["xhttp-opts"].(map[string]any)
	if !decimalRanges(opts, "sc-max-each-post-bytes", "sc-min-posts-interval-ms", "session-length", "uplink-chunk-size", "x-padding-bytes") {
		return false
	}
	download, _ := opts["download-settings"].(map[string]any)
	for _, direction := range []map[string]any{opts, download} {
		reuse, _ := direction["reuse-settings"].(map[string]any)
		if !decimalRanges(reuse, "max-concurrency", "max-connections", "c-max-reuse-times", "h-max-request-times", "h-max-reusable-secs") {
			return false
		}
	}
	return true
}

func decimalRanges(opts map[string]any, keys ...string) bool {
	for _, key := range keys {
		value, ok := opts[key]
		if !ok {
			continue
		}
		switch n := value.(type) {
		case string:
		case float64:
			if n < 0 || n >= 1<<53 || n != float64(int(n)) {
				return false
			}
			opts[key] = strconv.Itoa(int(n))
		default:
			return false
		}
	}
	return true
}
