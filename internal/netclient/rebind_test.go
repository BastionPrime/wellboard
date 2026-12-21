package netclient

import (
	"strings"
	"testing"
)

func TestVerifyActiveRebind(t *testing.T) {
	const valid = `{"profile_id":"p","revision":1,"guards_ready":true,"mesh_ready":false,"drift":false,"conflicts":[],"wan_up":[]}`
	if err := verifyActive([]byte(valid), "p", 1, true); err != nil {
		t.Fatal(err)
	}
	if verifyActive([]byte(valid), "p", 1, false) == nil {
		t.Fatal("missing mesh")
	}
	for _, change := range [][2]string{{`"p"`, `"q"`}, {`:1`, `:2`}, {`true`, `false`}, {`"drift":false`, `"drift":true`}, {`"drift":false,`, ``}, {`"conflicts":[]`, `"conflicts":["nft"]`}, {`"wan_up":[]`, `"wan_up":null`}} {
		if verifyActive([]byte(strings.Replace(valid, change[0], change[1], 1)), "p", 1, true) == nil {
			t.Fatal(change)
		}
	}
}
