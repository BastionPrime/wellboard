package nikki

import (
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// Subscription discovery (A3): read-only scan of the nikki
// mihomo config files for proxy-providers[].url values. WellBoard
// NEVER writes to /etc/nikki (invariant, see external rules);
// this file only reads.
//
// The owner's subscription URL is a SECRET: discovered values must not
// be printed to logs or tests. Handlers log counts and ids only.

// DefaultPaths lists the files scanned by DiscoverSubscriptionURLs
// when no explicit paths are given: the runtime config plus every
// profile YAML. The /etc/nikki/profiles/*.yaml glob is expanded by the
// caller (DefaultPathList returns it already expanded).
// RunConfigPath (the runtime config path, read-only) lives in
// external.go so the two readers share one definition.
const (
	// ProfilesGlob is the profile-file pattern (read-only).
	ProfilesGlob = "/etc/nikki/profiles/*.yaml"
)

// DefaultPathList expands DefaultPaths into a concrete file list
// (missing files are skipped silently by the discovery itself).
func DefaultPathList() []string {
	paths := []string{RunConfigPath}
	matches, err := filepath.Glob(ProfilesGlob)
	if err == nil {
		paths = append(paths, matches...)
	}
	return paths
}

// DiscoverSubscriptionURLs parses each YAML file (missing files are
// skipped silently) and collects the unique, sorted proxy-providers
// HTTP(S) URLs. Unreadable or partially invalid files are counted once in
// skipped; valid providers in a partially invalid file are still returned.
func DiscoverSubscriptionURLs(paths []string) (urls []string, skipped int) {
	seen := map[string]bool{}
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			if !os.IsNotExist(err) {
				skipped++
			}
			continue
		}
		found, err := providerURLs(data)
		if err != nil {
			skipped++
		}
		for _, u := range found {
			if !seen[u] {
				seen[u] = true
				urls = append(urls, u)
			}
		}
	}
	sort.Strings(urls)
	return urls, skipped
}

// providerURLs extracts http(s) urls from the top-level
// proxy-providers mapping of a mihomo config.
func providerURLs(data []byte) ([]string, error) {
	var doc map[string]any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, errProviderConfig
	}
	pp, ok := doc["proxy-providers"]
	if !ok {
		return nil, nil
	}
	providers, ok := pp.(map[string]any)
	if !ok {
		return nil, errProviderConfig
	}
	var out []string
	var invalid error
	for _, v := range providers {
		entry, ok := v.(map[string]any)
		if !ok {
			invalid = errProviderConfig
			continue
		}
		kind, hasType := entry["type"]
		typeName, typed := kind.(string)
		if hasType && (!typed || typeName == "") {
			invalid = errProviderConfig
			continue
		}
		value, hasURL := entry["url"]
		if !hasURL && typeName != "http" {
			continue
		}
		u, ok := value.(string)
		if !ok || !validDiscoveredURL(u) || (typeName != "" && typeName != "http") {
			invalid = errProviderConfig
			continue
		}
		out = append(out, u)
	}
	return out, invalid
}

var errProviderConfig = errors.New("invalid Nikki proxy provider settings")

// Match the URL vault's acceptance rules. Keep exact URL identity, including
// query parameters; do not normalize names or URLs to merge distinct feeds.
func validDiscoveredURL(raw string) bool {
	if len(raw) > 8192 || !utf8.ValidString(raw) || strings.ContainsAny(raw, " \t\r\n") {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" && u.User == nil
}
