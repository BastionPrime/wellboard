package subscription

import (
	"context"
	"encoding/json"
	"maps"
	"reflect"
	"testing"

	"github.com/wellboard/wellboard/internal/model"
)

type conflictFeed string

func (f conflictFeed) Fetch(context.Context, string, string, DeviceInfo) ([]byte, ResponseHeaders, error) {
	return []byte(f), ResponseHeaders{}, nil
}

func TestConflictingAnswerKeepsCatalog(t *testing.T) {
	const a = "  - {name: One, type: ss, server: 203.0.113.1, port: 443, cipher: aes-128-gcm, password: first}\n"
	const b = "  - {name: One, type: ss, server: 203.0.113.1, port: 443, cipher: aes-128-gcm, password: second}\n"
	for _, body := range []string{a + b, b + a, a + a + b} {
		st := testState()
		st.Servers = []model.Server{{ID: "saved", Name: "Old", SourceID: "sub_1", Type: "ss", Raw: map[string]any{"name": "Old", "server": "203.0.113.5", "port": 443}}}
		before, _ := json.Marshal(st.Servers)
		u := Updater{Fetcher: conflictFeed("proxies:\n" + body), HWID: "test", Device: &DeviceInfo{}}
		c, err := u.Prepare(context.Background(), st, "sub_1", true)
		if err != nil {
			t.Fatal(err)
		}
		after, _ := json.Marshal(c.State.Servers)
		original, _ := json.Marshal(st.Servers)
		if c.Result.Errors["sub_1"] != "conflicting server definitions in subscription" || len(c.Changes) != 0 || len(c.Versions) != 0 || string(before) != string(after) || string(before) != string(original) {
			t.Fatal("conflicting feed accepted or previous catalog changed")
		}
	}
}

func TestMergeConflictingAnswerAtomic(t *testing.T) {
	p := map[string]any{"name": "One", "server": "203.0.113.1", "port": 443, "type": "ss", "opts": map[string]any{"path": "/a"}}
	for _, key := range []string{"type", "opts", "password"} {
		q := maps.Clone(p)
		q[key] = "different"
		if key == "opts" {
			q[key] = map[string]any{"path": "/b"}
		}
		st := testState()
		res := Merge(st, "sub_1", []map[string]any{{"name": "New", "server": "203.0.113.5", "port": 443}, p, q})
		if !res.Conflict || res.Added != 0 || len(st.Servers) != 0 {
			t.Fatalf("partial merge on %s", key)
		}
	}
	q := maps.Clone(p)
	q["port"] = "443"
	st := testState()
	res := Merge(st, "sub_1", []map[string]any{p, q})
	if res.Added != 1 || len(st.Servers) != 1 {
		t.Fatal("normalized duplicates should collapse")
	}
	id := st.Servers[0].ID
	q["opts"] = map[string]any{"path": "/changed"}
	res = Merge(st, "sub_1", []map[string]any{q})
	if res.Updated != 1 || st.Servers[0].ID != id || !reflect.DeepEqual(st.Servers[0].Raw["opts"], q["opts"]) {
		t.Fatal("ordinary update rejected")
	}
}
