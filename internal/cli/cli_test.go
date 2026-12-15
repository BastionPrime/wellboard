package cli

import (
	"bytes"
	"os"
	"testing"
)

func TestValidateOffline(t *testing.T) {
	b, e := os.ReadFile("../../contracts/fixtures/acceptance-profile.json")
	if e != nil {
		t.Fatal(e)
	}
	var out bytes.Buffer
	if Run([]string{"validate"}, bytes.NewReader(b), &out, "") != 0 {
		t.Fatal(out.String())
	}
	if Run([]string{"validate"}, bytes.NewReader(append([]byte(`{"revision":1,`), b[1:]...)), &out, "") == 0 {
		t.Fatal("duplicate accepted")
	}
}
