package model

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
)

func TestProfileCorpus(t *testing.T) {
	raw, err := os.ReadFile("../../contracts/model/profile-cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases map[string]struct {
		Valid   bool
		Profile json.RawMessage
	}
	if err = json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for name, c := range cases {
		var p Profile
		if (StrictJSON(c.Profile, &p) && p.Validate() == nil) != c.Valid {
			t.Error(name)
		}
	}
	var p Profile
	if !StrictJSON(cases["geo"].Profile, &p) || p.Validate() != nil {
		t.Fatal("geo")
	}
	for _, id := range []string{"unknown", "geo", "a"} {
		p.Geography[0].Countries["de"] = RouteAction{"MESH", id}
		if p.Validate() == nil {
			t.Fatal(id)
		}
	}
	p.Geography[0].Countries["de"] = RouteAction{"SERVER", "a"}
	if p.Validate() == nil {
		t.Fatal("primary repeated inside group")
	}
	p.Geography[0].Countries["de"] = RouteAction{"BLOCK", ""}
	p.DefaultFailover.Targets = []string{"ab", "b"}
	if p.Validate() == nil {
		t.Fatal("expanded duplicate")
	}
	p.DefaultFailover.Targets = []string{"ab", "c"}
	p.DefaultAction.TargetID = "inferit"
	if p.Validate() == nil {
		t.Fatal("mesh is not a geo policy")
	}
}
func TestProfileCollections(t *testing.T) {
	b, e := json.Marshal(Profile{Rules: List[Rule]{{}}, Services: List[Service]{{}}})
	if e != nil || bytes.Contains(b, []byte("null")) {
		t.Fatal(string(b), e)
	}
}

func TestProfileWireFields(t *testing.T) {
	for _, tc := range []struct {
		raw string
		dst any
	}{
		{`{"kind":"BLOCK","target_id":""}`, &RouteAction{}},
		{`{"kind":"BYPASS","target_id":""}`, &RouteAction{}},
		{`{"kind":"DIRECT","unknown":true}`, &RouteAction{}},
		{`{"kind":"BLOCK","target_id":""}`, &FailurePolicy{}},
		{`{"kind":"DIRECT","final":""}`, &FailurePolicy{}},
		{`{"kind":"FALLBACK","targets":["a"],"target_id":"","final":"BLOCK"}`, &FailurePolicy{}},
		{`{"id":"s","name":"s","url_ref":"ref"}`, &Subscription{}},
		{`{"id":"a","name":"a","type":"ss"}`, &ProfileServer{}},
		{`{"id":"w","interface":"wan"}`, &WanBinding{}},
	} {
		if StrictJSON([]byte(tc.raw), tc.dst) {
			t.Errorf("decoded %s", tc.raw)
		}
	}
}

func TestStandalone(t *testing.T) {
	p := Profile{ID: "profile", SchemaVersion: 1, Revision: 1, DefaultAction: RouteAction{Kind: "DIRECT"}}
	raw, _ := json.Marshal(p)
	if err := json.Unmarshal(raw, &p); err != nil || !p.Standalone() {
		t.Fatal("DIRECT")
	}
	p.Servers = []ProfileServer{{ID: "edge", Name: "Edge", Type: "vless"}}
	p.ServerGroups = []ServerGroup{{ID: "pool", Name: "Pool", Strategy: "ordered", ServerIDs: []string{"edge"}}}
	p.DefaultAction = RouteAction{Kind: "GROUP", TargetID: "pool"}
	if !p.Standalone() {
		t.Fatal("ordinary group")
	}
	for _, kind := range []string{"MESH", "GEO_AUTO", "UNKNOWN", "BYPASS"} {
		q := p
		q.DefaultAction = RouteAction{Kind: kind}
		if q.Standalone() {
			t.Fatal(kind)
		}
	}
	p.MeshEndpoints = []MeshEndpoint{{ID: "mesh", Interface: "wg1"}}
	if p.Standalone() {
		t.Fatal("mesh inventory")
	}
	p.Geography = []GeoPolicy{{ID: "geo", Countries: map[string]RouteAction{"de": {Kind: "MESH", TargetID: "mesh"}}, Default: RouteAction{Kind: "BLOCK"}}}
	p.DefaultAction = RouteAction{Kind: "GEO_AUTO", TargetID: "geo"}
	if p.Validate() != nil || p.Standalone() {
		t.Fatal("indirect mesh")
	}
}

func TestNestedGroupValidation(t *testing.T) {
	p := Profile{ID: "profile", SchemaVersion: 1, Revision: 1, DefaultAction: RouteAction{Kind: "GROUP", TargetID: "root"}, Servers: []ProfileServer{{ID: "fi", Name: "FI", Type: "vless"}, {ID: "nl", Name: "NL", Type: "vless"}, {ID: "vn", Name: "VN", Type: "vless"}}, ServerGroups: []ServerGroup{{ID: "root", Name: "Root", Strategy: "ordered", ServerIDs: []string{"eu", "vn"}}, {ID: "eu", Name: "Europe", Strategy: "fallback", ServerIDs: []string{"fi", "nl"}}}}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if !StrictJSON(raw, &p) || !p.Standalone() {
		t.Fatal("forward reference rejected")
	}
	if p.ServerGroups[0].ServerIDs[0] != "eu" {
		t.Fatal("group flattened in profile")
	}
	p.DefaultFailover = &FailurePolicy{Kind: "FALLBACK", TargetID: "fi", Final: "BLOCK"}
	if p.Validate() == nil {
		t.Fatal("nested primary reused as reserve")
	}
	p.DefaultFailover = nil
	p.DefaultAction = RouteAction{Kind: "DIRECT"}
	for _, members := range [][]string{{"root"}, {"eu"}, {"unknown"}, {"fi", "fi"}, {"fi", "vn"}} {
		p.ServerGroups[1].ServerIDs = members
		if p.Validate() == nil {
			t.Errorf("accepted invalid inactive branch %v", members)
		}
	}
}
