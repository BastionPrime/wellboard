package model

import (
	"strings"
	"testing"
)

func TestValidSubscriptionURL(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		ok   bool
	}{
		{"plain", "https://example.com/feed", true},
		{"port", "https://example.com:8443/feed", true},
		{"max port", "https://example.com:65535/", true},
		{"empty", "", false},
		{"not https", "http://example.com/feed", false},
		{"scheme case", "HTTPS://example.com/feed", false},
		{"missing host", "https://", false},
		{"userinfo", "https://user:pass@example.com/feed", false},
		{"fragment", "https://example.com/feed#top", false},
		{"space", "https://example.com/a b", false},
		{"tab", "https://example.com/\tf", false},
		{"colon empty port", "https://example.com:/feed", false},
		{"zero port", "https://example.com:0/feed", false},
		{"port overflow", "https://example.com:65536/feed", false},
		{"port garbage", "https://example.com:8x443/feed", false},
		{"too long", "https://example.com/" + strings.Repeat("a", 8192), false},
	}
	for _, tc := range cases {
		if got := ValidSubscriptionURL(tc.raw); got != tc.ok {
			t.Errorf("ValidSubscriptionURL(%q) = %v, want %v (%s)", tc.raw, got, tc.ok, tc.name)
		}
	}
}
