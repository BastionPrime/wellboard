package contracts

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

func TestRouteWire(t *testing.T) {
	b, err := os.ReadFile("../../contracts/v0/fixtures.json")
	if err != nil {
		t.Fatal(err)
	}
	var examples map[string]struct {
		Response struct{ Data json.RawMessage }
	}
	if err = json.Unmarshal(b, &examples); err != nil {
		t.Fatal(err)
	}
	raw := examples["routes.explain"].Response.Data
	var r Route
	var want, got any
	if json.Unmarshal(raw, &want) != nil || json.Unmarshal(raw, &r) != nil {
		t.Fatal("invalid route reply")
	}
	out, err := json.Marshal(r)
	if err != nil || json.Unmarshal(out, &got) != nil || !reflect.DeepEqual(got, want) {
		t.Fatal("route reply lost fields")
	}
}
