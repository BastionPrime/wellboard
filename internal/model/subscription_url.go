package model

import (
	"net/url"
	"strconv"
	"strings"
	"unicode"
)

// ValidSubscriptionURL reports whether raw is an acceptable subscription URL:
// HTTPS scheme, no userinfo, whitespace or fragments, a non-empty host, a
// valid explicit port, and length within the 8192-byte limit.
func ValidSubscriptionURL(raw string) bool {
	if len(raw) > 8192 || !strings.HasPrefix(raw, "https://") || strings.Contains(raw, "#") || strings.IndexFunc(raw, unicode.IsSpace) >= 0 {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if port := u.Port(); port != "" {
		n, e := strconv.ParseUint(port, 10, 16)
		if e != nil || n == 0 {
			return false
		}
	}
	return true
}
