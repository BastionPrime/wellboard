package profilecmd

import "testing"

func TestUCI104ServiceGuard(t *testing.T) {
	for _, name := range []string{"nikki", "wellboard", "wellboard-core"} {
		for _, raw := range []string{`{}`, `{"` + name + `":{}}`, `{"` + name + `":{"instances":{}}}`} {
			if !idleService104(name, []byte(raw)) {
				t.Fatal("idle rejected", name)
			}
		}
		for _, raw := range []string{`null`, `[]`, `{"other":{}}`, `{"` + name + `":null}`, `{"` + name + `":{"instances":{"worker":{"running":false}}}}`, `{"` + name + `":{"instances":{"worker":{"running":true}}}}`, `{"` + name + `":{},"` + name + `":{}}`, `{"` + name + `":{"instances":null}}`} {
			if idleService104(name, []byte(raw)) {
				t.Fatal("unsafe service accepted", name)
			}
		}
	}
	if !clearTables104("table inet fw4\ntable ip other\n") {
		t.Fatal("unrelated tables")
	}
	for _, raw := range []string{"table ip nikki", "table inet wellboard", "table inet fw4\ntable ip6 nikki\n", "table inet \"nikki\"", "unknown"} {
		if clearTables104(raw) {
			t.Fatal("unsafe table accepted", raw)
		}
	}
}
