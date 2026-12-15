package api

import (
	"context"
	"encoding/json"
	c "github.com/wellboard/wellboard/internal/contracts"
	"github.com/wellboard/wellboard/internal/model"
	"os"
	"testing"
)

func TestACLMatrixUnit(t *testing.T) {
	raw, err := os.ReadFile("../../openwrt/files/usr/share/rpcd/acl.d/wellboard.json")
	if err != nil {
		t.Fatal(err)
	}
	var acl map[string]struct {
		Read, Write struct{ Ubus map[string][]string }
	}
	if err = json.Unmarshal(raw, &acl); err != nil {
		t.Fatal(err)
	}
	ex := loadExamples(t)
	for role, rights := range acl {
		for access, methods := range map[string][]string{"read": rights.Read.Ubus["wellboard"], "write": rights.Write.Ubus["wellboard"]} {
			g := grants{}
			for _, name := range methods {
				if _, ok := catalog[name]; !ok {
					t.Fatal(name)
				}
				g[name] = true
			}
			m := NewManager(g, nil)
			for name, spec := range catalog {
				read := spec.Role == "read" || spec.Role == "connections" || spec.Role == "tasks"
				if g[name] != (role == "wellboard-"+spec.Role && read == (access == "read")) {
					t.Fatal(role, name)
				}
				if !g[name] {
					r := m.Call(context.Background(), testSID, name, ex[name].Request)
					if r.Error == nil || r.Error.Code != "forbidden" {
						t.Fatal(role, name)
					}
				}
			}
		}
	}
}
func TestAcceptanceAndDelta(t *testing.T) {
	b, e := os.ReadFile("../../contracts/fixtures/acceptance-profile.json")
	if e != nil {
		t.Fatal(e)
	}
	var p model.Profile
	if !model.StrictJSON(b, &p) || p.Validate() != nil {
		t.Fatal("acceptance")
	}
	p.Rules[0].Condition = p.Rules[1].Condition
	if p.Validate() == nil {
		t.Fatal("domain bypass")
	}
	for _, raw := range []string{`{"since":"!"}`, `{"limit":201}`, `{"family":5}`, `{"offset":-1}`} {
		if _, ok := decodeCall("connections.list", catalog["connections.list"], []byte(raw)); ok {
			t.Fatal(raw)
		}
	}
	r := c.Request{Since: "a", Limit: 1}
	page := c.Connections{Connections: []model.Connection{}, Cursor: "b", BaseCursor: "a", Removed: []string{"old"}}
	if !validPage(page, r) {
		t.Fatal("delta")
	}
	page.BaseCursor = "x"
	if validPage(page, r) {
		t.Fatal("gap")
	}
}
