package api

import (
	"context"
	"encoding/json"
	"fmt"
	c "github.com/wellboard/wellboard/internal/contracts"
	"github.com/wellboard/wellboard/internal/nikki"
	"os"
	"testing"
)

func TestRulesNikkiDraft(t *testing.T) {
	old := nikki.RunConfigPath
	nikki.RunConfigPath = t.TempDir() + "/rules.yaml"
	t.Cleanup(func() { nikki.RunConfigPath = old })
	st := new(testProfile)
	b, e := os.ReadFile("../../contracts/fixtures/acceptance-profile.json")
	if e != nil || json.Unmarshal(b, &st.p) != nil || st.p.Validate() != nil {
		t.Fatal("fixture")
	}
	before, _ := json.Marshal(st.p)
	grants := grants{rulesImportMethod: true, "config.diff": true, "config.cancel": true}
	m := NewManager(grants, st)
	call := func(method string, rev uint64) c.Reply {
		return m.Call(context.Background(), testSID, method, []byte(fmt.Sprintf("{\"revision\":%d}", rev)))
	}
	write := func(target string) {
		if err := os.WriteFile(nikki.RunConfigPath, []byte("rules:\n  - DOMAIN,example.org,"+target+"\n  - MATCH,REJECT\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("DIRECT")
	rev := st.p.Revision
	if r := call(rulesImportMethod, rev); r.Error == nil || r.Error.Code != "forbidden" {
		t.Fatal(r)
	}
	grants["config.save"] = true
	r := call(rulesImportMethod, rev)
	if r.Error != nil {
		t.Fatal(r.Error)
	}
	next := r.Data.(c.NikkiRules)
	if next.Revision != rev+1 || next.Rules != 1 {
		t.Fatal(next)
	}
	if r := call(rulesImportMethod, rev); r.Error == nil || r.Error.Code != "conflict" {
		t.Fatal(r)
	}
	write("unknown-policy")
	if r := call(rulesImportMethod, next.Revision); r.Error == nil || r.Error.Code != "invalid" || r.Error.Message != "nikki:1:target" {
		t.Fatal(r)
	}
	diff := call("config.diff", next.Revision).Data.(c.Diff)
	after, _ := json.Marshal(diff.Active)
	if string(before) != string(after) || diff.Draft.DefaultAction.Kind != "BLOCK" || diff.Draft.Rules[0].Action.Kind != "DIRECT" {
		t.Fatal("policy mismatch")
	}
	if r := call("config.cancel", next.Revision); r.Error != nil || m.draft != nil {
		t.Fatal(r)
	}
}

func TestRulesNikkiRejectionContract(t *testing.T) {
	old := nikki.RunConfigPath
	nikki.RunConfigPath = t.TempDir() + "/rules.yaml"
	t.Cleanup(func() { nikki.RunConfigPath = old })
	st := new(testProfile)
	b, e := os.ReadFile("../../contracts/fixtures/acceptance-profile.json")
	if e != nil || json.Unmarshal(b, &st.p) != nil || st.p.Validate() != nil {
		t.Fatal("fixture")
	}
	m := NewManager(grants{rulesImportMethod: true, "config.save": true, "config.diff": true, "config.cancel": true}, st)
	call := func(method string, rev uint64) c.Reply {
		return m.Call(context.Background(), testSID, method, []byte(fmt.Sprintf("{\"revision\":%d}", rev)))
	}
	write := func(body string) {
		if err := os.WriteFile(nikki.RunConfigPath, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	rev := st.p.Revision
	write("rules:\n  - DOMAIN,example.org,DIRECT\n  - MATCH,REJECT\n")
	ok := call(rulesImportMethod, rev)
	if ok.Error != nil {
		t.Fatal(ok.Error)
	}
	next := ok.Data.(c.NikkiRules)
	baseline, _ := json.Marshal(call("config.diff", next.Revision).Data.(c.Diff))

	// Classified rejections: exact message over the UI contract, no data,
	// rule text and profile text never leak into the reply, draft intact.
	cases := []struct{ name, body, want string }{
		{"process", "rules:\n  - PROCESS-NAME,/usr/bin/curl,DIRECT\n  - MATCH,REJECT\n", "nikki:1:process"},
		{"target", "rules:\n  - DOMAIN,example.org,Missing-Group\n  - MATCH,REJECT\n", "nikki:1:target"},
		{"policy", "rules:\n  - DOMAIN,example.org,PASS\n  - MATCH,REJECT\n", "nikki:1:target"},
		{"modifier", "rules:\n  - DOMAIN,example.org,DIRECT,extra\n  - MATCH,REJECT\n", "nikki:1:modifier"},
		{"condition", "rules:\n  - FOO,example.org,DIRECT\n  - MATCH,REJECT\n", "nikki:1:condition"},
		{"prefix", "rules:\n  - IP-CIDR,192.168.1.1/33,DIRECT\n  - MATCH,REJECT\n", "nikki:1:condition"},
		{"no match", "rules:\n  - DOMAIN,example.org,DIRECT\n", "nikki:1:match"},
		{"match not last", "rules:\n  - MATCH,REJECT\n  - MATCH,REJECT\n", "nikki:1:match"},
		{"second rule", "rules:\n  - DOMAIN,example.org,DIRECT\n  - PROCESS-NAME,/bin/sh,DIRECT\n  - MATCH,REJECT\n", "nikki:2:process"},
	}
	for _, tc := range cases {
		write(tc.body)
		r := call(rulesImportMethod, next.Revision)
		if r.Data != nil || r.Error == nil || r.Error.Code != "invalid" || r.Error.Message != tc.want {
			t.Fatalf("%s: got %+v, want message %q", tc.name, r.Error, tc.want)
		}
		d, _ := json.Marshal(call("config.diff", next.Revision).Data.(c.Diff))
		if string(d) != string(baseline) {
			t.Fatalf("%s: draft or active changed on rejection", tc.name)
		}
	}

	// Unclassified failures keep the generic invalid with no message.
	write("rules:\n")
	if r := call(rulesImportMethod, next.Revision); r.Data != nil || r.Error == nil || r.Error.Code != "invalid" || r.Error.Message != "" {
		t.Fatal(r)
	}
	for reason, want := range map[string]string{
		"process":              "process",
		"target":               "target",
		"unsupported policy":   "target",
		"expected final MATCH": "match",
		"missing final MATCH":  "match",
		"invalid position or unsupported modifier":           "modifier",
		"unsupported condition":                              "condition",
		"invalid address family or prefix":                   "condition",
		"unsupported category selector":                      "condition",
		"need a valid empty routing policy and source rules": "",
		"private detail /usr/bin/curl leaked":                "",
	} {
		if got := nikkiReason(reason); got != want {
			t.Fatalf("nikkiReason(%q) = %q, want %q", reason, got, want)
		}
	}
}
