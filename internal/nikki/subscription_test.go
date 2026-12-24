package nikki

import (
	"os"
	"path/filepath"
	"testing"
)

// Fake URLs only (secret rule: never real subscription URLs in tests).
const (
	fakeURL1 = "https://example.invalid/sub/one"
	fakeURL2 = "https://example.invalid/sub/two"
)

const runConfigFixture = `mixed-port: 7890
external-controller: 127.0.0.1:9090
proxy-providers:
  provider-a:
    type: http
    url: ` + fakeURL1 + `
    interval: 3600
    path: ./providers/a.yaml
  provider-b:
    type: file
    path: ./providers/b.yaml
proxies: []
`

const profileFixture = `proxy-providers:
  provider-c:
    type: http
    url: ` + fakeURL2 + `
  provider-d:
    type: http
    url: ` + fakeURL1 + `
`

const noProvidersFixture = `mixed-port: 7890
proxies:
  - name: x
    type: ss
`

func writeFixtures(t *testing.T) (dir string, paths []string) {
	t.Helper()
	dir = t.TempDir()
	run := filepath.Join(dir, "run-config.yaml")
	prof := filepath.Join(dir, "profile.yaml")
	if err := os.WriteFile(run, []byte(runConfigFixture), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(prof, []byte(profileFixture), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir, []string{run, prof}
}

func TestDiscoverSubscriptionURLs(t *testing.T) {
	_, paths := writeFixtures(t)
	urls, skipped := DiscoverSubscriptionURLs(paths)
	if skipped != 0 {
		t.Fatalf("skipped = %d, want 0", skipped)
	}
	// Unique + sorted: provider-d repeats provider-a's URL.
	if len(urls) != 2 {
		t.Fatalf("urls = %v, want 2 entries", urls)
	}
	if urls[0] != fakeURL1 || urls[1] != fakeURL2 {
		t.Fatalf("urls = %v, want sorted unique set", urls)
	}
}

func TestDiscoverSkipsMissingFiles(t *testing.T) {
	urls, skipped := DiscoverSubscriptionURLs([]string{"/nonexistent/nikki/config.yaml"})
	if len(urls) != 0 || skipped != 0 {
		t.Fatalf("missing file must be skipped silently: urls=%v skipped=%d", urls, skipped)
	}
}

func TestDiscoverNoProviders(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "no-providers.yaml")
	if err := os.WriteFile(p, []byte(noProvidersFixture), 0o600); err != nil {
		t.Fatal(err)
	}
	urls, skipped := DiscoverSubscriptionURLs([]string{p})
	if len(urls) != 0 || skipped != 0 {
		t.Fatalf("no proxy-providers: urls=%v skipped=%d", urls, skipped)
	}
}

func TestDiscoverSkipsBrokenYAML(t *testing.T) {
	dir := t.TempDir()
	broken := filepath.Join(dir, "broken.yaml")
	if err := os.WriteFile(broken, []byte("proxy-providers: [unclosed"), 0o600); err != nil {
		t.Fatal(err)
	}
	good := filepath.Join(dir, "good.yaml")
	if err := os.WriteFile(good, []byte(profileFixture), 0o600); err != nil {
		t.Fatal(err)
	}
	urls, skipped := DiscoverSubscriptionURLs([]string{broken, good})
	if skipped != 1 {
		t.Fatalf("skipped = %d, want 1 (broken file)", skipped)
	}
	if len(urls) != 2 {
		t.Fatalf("urls = %v, want 2 from the good file", urls)
	}
}

func TestDefaultPathList(t *testing.T) {
	// On a dev host /etc/nikki does not exist: just the run config.
	paths := DefaultPathList()
	if len(paths) < 1 || paths[0] != RunConfigPath {
		t.Fatalf("DefaultPathList must start with %s, got %v", RunConfigPath, paths)
	}
	for _, p := range paths {
		if filepath.Dir(p) != "/etc/nikki/run" && filepath.Dir(p) != "/etc/nikki/profiles" {
			t.Fatalf("unexpected path outside /etc/nikki: %s", p)
		}
	}
}

func TestDiscoverSimilarProviderNamesWithInvalidSibling(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	const doc = `proxy-providers:
  eatmeat:
    type: http
    url: https://example.invalid/feed?mode=one
  eatmeat-2:
    type: http
    url: https://example.invalid/feed?mode=two
  eatmeat-duplicate:
    type: http
    url: https://example.invalid/feed?mode=two
  bad:
    type: http
    url: https://user@example.invalid/feed
  local:
    type: file
    path: ./cache.yaml
proxy-groups:
  - name: outer
    type: select
    proxies: [inner, DIRECT]
  - name: inner
    type: fallback
    use: [eatmeat, eatmeat-2]
`
	if err := os.WriteFile(path, []byte(doc), 0600); err != nil {
		t.Fatal(err)
	}
	urls, skipped := DiscoverSubscriptionURLs([]string{path})
	if skipped != 1 || len(urls) != 2 || urls[0] != "https://example.invalid/feed?mode=one" || urls[1] != "https://example.invalid/feed?mode=two" {
		t.Fatal("valid distinct providers were lost or invalid provider accepted")
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != doc {
		t.Fatal("discovery modified runtime configuration")
	}
}

func TestUCISimilarNamesKeepDistinctFeeds(t *testing.T) {
	const doc = `{"values":{
 "cfg3": {".type":"subscription", ".index":2, "name":"Provider 2", "url":"https://example.invalid/sub?account=beta"},
 "cfg1": {".type":"subscription", ".index":0, "name":"Provider 2", "url":"https://example.invalid/sub?account=alpha"},
 "cfg4": {".type":"subscription", ".index":3, "name":"Provider", "url":"https://example.invalid/sub?account=beta"},
 "cfg2": {".type":"subscription", ".index":1, "name":"Provider", "url":"https://example.invalid/sub?account=gamma"}
 }}`
	entries, err := subscriptionEntries([]byte(doc))
	if err != nil || len(entries) != 3 {
		t.Fatalf("got %d entries, want 3 distinct subscriptions: %v", len(entries), err)
	}
	for i, want := range []SubscriptionEntry{
		{Name: "Provider 2", URL: "https://example.invalid/sub?account=alpha"},
		{Name: "Provider", URL: "https://example.invalid/sub?account=gamma"},
		{Name: "Provider 2", URL: "https://example.invalid/sub?account=beta"},
	} {
		if entries[i].Name != want.Name || entries[i].URL != want.URL {
			t.Fatalf("lost source identity at index %d", i)
		}
	}
}

func TestMalformedProviderType(t *testing.T) {
	for _, kind := range []string{"false", "42", "null", "[]", "{}", "''"} {
		data := "proxy-providers:\n  valid: {url: https://example.invalid/ok}\n  invalid: {type: " + kind + ", url: https://example.invalid/bad}\n"
		urls, err := providerURLs([]byte(data))
		if err == nil || len(urls) != 1 || urls[0] != "https://example.invalid/ok" {
			t.Fatal("wrong provider selection", kind)
		}
	}
}
