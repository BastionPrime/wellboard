package main

import (
	"encoding/json"
	c "github.com/wellboard/wellboard/internal/contracts"
	"os"
	"testing"
)

func TestInstalledACL(t *testing.T) {
	b, e := os.ReadFile("../../openwrt/files/usr/share/rpcd/acl.d/wellboard.json")
	if e != nil {
		t.Fatal(e)
	}
	var acl map[string]struct {
		Read, Write struct{ Ubus map[string][]string }
	}
	if e = json.Unmarshal(b, &acl); e != nil {
		t.Fatal(e)
	}
	methods := c.Methods()
	for _, absent := range []string{"servers.check", "subscriptions.refresh", "connections.close", "diagnostics.run", "backup.export_secrets", "routes.explain"} {
		delete(methods, absent)
	}
	for role, g := range acl {
		for read, names := range map[bool][]string{true: g.Read.Ubus["wellboard"], false: g.Write.Ubus["wellboard"]} {
			for _, name := range names {
				spec, ok := methods[name]
				if !ok || role != "wellboard-"+spec.Role || read != (spec.Role == "read" || spec.Role == "connections" || spec.Role == "tasks") {
					t.Fatal(role, name)
				}
				delete(methods, name)
			}
		}
	}
	if len(methods) != 0 {
		t.Fatal(methods)
	}
}
