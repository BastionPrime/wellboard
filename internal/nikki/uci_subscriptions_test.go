package nikki

import (
	"strings"
	"testing"
)

func TestSubscriptionValues(t *testing.T) {
	data := []byte(`{"values":{"a":{".type":"subscription","url":"https://example.invalid/sub/one","info_url":"https://info.invalid"},"b":{".type":"subscription","url":"https://example.invalid/sub/two"},"other":{".type":"config","url":"https://ignored.invalid"},"headers":{".type":"subscription_header","value":"https://ignored.invalid"}}}`)
	values, err := subscriptionValues(data)
	seen := map[string]bool{}
	for _, u := range values {
		seen[u] = true
	}
	if err != nil || len(values) != 2 || !seen[fakeURL1] || !seen[fakeURL2] {
		t.Fatal("wrong selection of UCI urls")
	}
	for _, bad := range []string{`{}`, `{"values":null}`, `{"values":{"bad":{".type":"subscription","url":[]}}}`, `{"values":{"bad":{".type":"subscription","url":"file:///tmp/x"}}}`, `{"values":{"bad":{".type":"subscription","url":"http://user@example.invalid/x"}}}`} {
		if v, e := subscriptionValues([]byte(bad)); e == nil || len(v) != 0 {
			t.Fatal("accepted invalid UCI input")
		}
	}
	if v, e := subscriptionValues([]byte(`{"values":{}}`)); e != nil || len(v) != 0 {
		t.Fatal("empty UCI result")
	}
}

func TestSubscriptionEntryOrder(t *testing.T) {
	for _, tc := range []struct {
		input string
		first string
	}{
		{`{"values":{"a":{".type":"subscription",".index":7,"name":"Второй","url":"https://a.invalid/f"},"z":{".type":"subscription",".index":1,"name":"Первый","url":"https://z.invalid/f"}}}`, "Первый"},
		{`{"values":{"z":{".type":"subscription","name":"Первый","url":"https://z.invalid/f"},"a":{".type":"subscription","name":"Второй","url":"https://a.invalid/f"}}}`, "Первый"},
	} {
		entries, err := subscriptionEntries([]byte(tc.input))
		if err != nil || len(entries) != 2 || entries[0].Name != tc.first || entries[0].URL != "https://z.invalid/f" || entries[1].Name != "Второй" {
			t.Fatal("wrong UCI order or label")
		}
	}
}

func TestSubscriptionEntryLabels(t *testing.T) {
	for _, label := range []string{`"https://a.invalid/test"`, `"abc\nxyz"`, `"secretparam"`, `"longpathpart"`, `["hidden"]`, `"a.invalid"`} {
		data := []byte(`{"values":{"x":{".type":"subscription","url":"https://a.invalid/longpathpart?token=secretparam","name":` + label + `,"info_url":"https://ignored.invalid","update":"1234"}}}`)
		entries, err := subscriptionEntries(data)
		if err != nil || len(entries) != 1 || entries[0].Name != "" {
			t.Fatal("unsafe label or invalid fallback")
		}
	}
}

func TestSubscriptionLabelAcrossFeeds(t *testing.T) {
	data := []byte(`{"values":{"a":{".type":"subscription","url":"https://z.invalid/one","name":"Feed abc1234"},"b":{".type":"subscription","url":"https://a.invalid/two?token=abc1234","name":"Резерв"},"c":{".type":"subscription","url":"https://z.invalid/one","name":"Основной"}}}`)
	entries, err := subscriptionEntries(data)
	if err != nil || len(entries) != 2 || entries[0].Name != "Основной" || entries[1].Name != "Резерв" || entries[0].URL != "https://z.invalid/one" {
		t.Fatal("wrong label or URL order")
	}
}

func TestSubscriptionEntryLabelsMig181(t *testing.T) {
	data := []byte(`{"values":{
		"north":{".type":"subscription",".index":0,"url":"https://192.0.2.2:18481/north","name":"North 180"},
		"south":{".type":"subscription",".index":1,"url":"https://192.0.2.2:18481/south","name":"South 180"},
		"dupe":{".type":"subscription",".index":2,"url":"https://192.0.2.2:18481/north","name":"Dupe 180"}
	}}`)
	entries, err := subscriptionEntries(data)
	if err != nil || len(entries) != 2 {
		t.Fatal("expected two distinct subscription entries")
	}
	if entries[0].URL != "https://192.0.2.2:18481/north" || entries[0].Name != "North 180" ||
		entries[1].URL != "https://192.0.2.2:18481/south" || entries[1].Name != "South 180" {
		t.Fatal("expected original North and South labels in UCI order")
	}
}

func TestSubscriptionEntryHidesURLTokens(t *testing.T) {
	for _, tc := range []struct {
		name  string
		url   string
		label string
	}{
		{name: "short_query_overrides_word", url: "https://example.invalid/north?token=north", label: "North 180"},
		{name: "path_only", url: "https://example.invalid/north", label: "North"},
		{name: "embedded_path", url: "https://example.invalid/north", label: "abcNorth123"},
		{name: "nested_path", url: "https://example.invalid/sub/north", label: "North 180"},
		{name: "encoded_path", url: "https://example.invalid/n%6Frth", label: "North 180"},
		{name: "query_value", url: "https://example.invalid/north?token=samplephrase", label: "Feed SamplePhrase 180"},
		{name: "long_path_token", url: "https://example.invalid/longsyntheticcredentialsegment", label: "Feed LongSyntheticCredentialSegment 180"},
		{name: "mixed_path_token", url: "https://example.invalid/a7b9k2", label: "Feed A7B9K2 180"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := []byte(`{"values":{"x":{".type":"subscription","url":"` + tc.url + `","name":"` + tc.label + `"}}}`)
			entries, err := subscriptionEntries(data)
			if err != nil || len(entries) != 1 || entries[0].URL != tc.url || entries[0].Name != "" {
				t.Fatal("expected valid subscription with unsafe label hidden")
			}
		})
	}
}

func TestSubscriptionLabelPathScope(t *testing.T) {
	data := []byte(`{"values":{"a":{".type":"subscription","url":"https://one.invalid/north/mihomo","name":"North 180"},"b":{".type":"subscription","url":"https://two.invalid/south","name":"North 181"},"c":{".type":"subscription","url":"https://three.invalid/abcdef","name":"Feed abcdef"}}}`)
	entries, err := subscriptionEntries(data)
	if err != nil || len(entries) != 3 || entries[0].Name != "North 180" || entries[1].Name != "" || entries[2].Name != "" {
		t.Fatal("display word exception was not scoped to the source")
	}
}

func TestSubscriptionEntriesDeduplicateExactURL(t *testing.T) {
	data := []byte(`{"values":{
		"first":{".type":"subscription",".index":0,"url":"https://feeds.example.invalid/feed?mode=alpha","name":"Primary"},
		"second":{".type":"subscription",".index":1,"url":"https://feeds.example.invalid/feed?mode=beta","name":"Secondary"},
		"duplicate":{".type":"subscription",".index":2,"url":"https://feeds.example.invalid/feed?mode=alpha","name":"Duplicate"},
		"invalid":{".type":"subscription",".index":3,"url":"file:///tmp/fixture","name":"Invalid"}
	}}`)
	entries, err := subscriptionEntries(data)
	if err != errUCI || len(entries) != 2 {
		t.Fatal("expected two valid distinct entries and a validation error")
	}
	if entries[0].URL != "https://feeds.example.invalid/feed?mode=alpha" || entries[0].Name != "Primary" ||
		entries[1].URL != "https://feeds.example.invalid/feed?mode=beta" || entries[1].Name != "Secondary" {
		t.Fatal("expected query variants in input order and the first label for an exact duplicate")
	}
}

func TestOfflinePreferences(t *testing.T) {
	const first = `{".type":"subscription","section":"first","url":"https://one.invalid/x","prefer":"local"}`
	const second = `{".type":"subscription","section":"second","url":"https://two.invalid/x"}`
	var count int
	items, err := parseSubscriptionEntries([]byte(`{"values":{"a":`+first+`,"b":`+second+`}}`), &count)
	if err != nil || count != 2 || len(items) != 2 || items[0].Prefer != "local" || items[1].Prefer != "remote" {
		t.Fatal("wrong startup preferences")
	}
	for _, extra := range []string{`"remote"`, `"unknown"`, `[]`, `null`} {
		raw := []byte(`{"values":{"a":` + first + `,"b":{".type":"subscription","section":"extra","url":"https://one.invalid/x","prefer":` + extra + `}}}`)
		if got, err := parseSubscriptionEntries(raw, &count); err == nil || len(got) != 0 {
			t.Fatal("ambiguous or invalid preference accepted")
		}
	}
}

func TestOfflineDuplicateRequiresSection(t *testing.T) {
	raw := []byte(`{"values":{"a":{".type":"subscription","url":"https://one.invalid/x"},"b":{".type":"subscription","section":"second","url":"https://one.invalid/x"}}}`)
	var count int
	if got, err := parseSubscriptionEntries(raw, &count); err == nil || len(got) != 0 {
		t.Fatal("unmapped section ignored")
	}
}

func TestUnambiguousFactorySource(t *testing.T) {
	const factory = `config subscription 'subscription'
	option name 'default'
	option url 'http://example.com/default.yaml'
	option user_agent 'clash'
	option prefer 'remote'
`
	const other = `config subscription 'other'
	option name 'Example'\''s feed'
	option url 'https://other.invalid/feed'
`
	entries := []SubscriptionEntry{{URL: "https://other.invalid/feed", Sections: []string{"other"}}}
	for _, tc := range []struct {
		name, config string
		ok           bool
	}{
		{"other profile", "config config 'config'\n option profile 'subscription:other'\n" + factory + other, true},
		{"comment", factory + "# config subscription 'subscription'\n" + other, true},
		{"overwritten option", strings.Replace(factory, "option name 'default'", "option name 'changed'\n option name 'default'", 1) + other, false},
		{"duplicate option", factory + " option prefer 'remote'\n" + other, false},
		{"duplicate section", factory + factory + other, false},
		{"section redeclared", factory + "config subscription 'subscription'\n" + other, false},
		{"extra option", factory + " option enabled '0'\n" + other, false},
		{"list instead of option", strings.Replace(factory, "option prefer", "list prefer", 1) + other, false},
		{"overwritten profile", "config config 'config'\n option profile 'subscription:subscription'\n option profile 'subscription:other'\n" + factory + other, false},
		{"bare reference", factory + other + "config subscription_header 'hdr'\n option target 'subscription'\n", false},
		{"list reference", factory + other + "config config 'config'\n list targets 'nikki.subscription'\n", false},
		{"anonymous selector", factory + other + "config config 'config'\n option profile 'subscription:@subscription[0]'\n", false},
		{"unresolved profile", factory + other + "config config 'config'\n option profile 'subscription:unknown'\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := unambiguousFactorySource([]byte(tc.config), entries); got != tc.ok {
				t.Fatalf("factory source proof: got %t, want %t", got, tc.ok)
			}
		})
	}
}
