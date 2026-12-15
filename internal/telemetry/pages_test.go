package telemetry

import (
	"context"
	"encoding/json"
	c "github.com/wellboard/wellboard/internal/contracts"
	"github.com/wellboard/wellboard/internal/model"
	"strconv"
	"testing"
)

func TestPages(t *testing.T) {
	raw := make([]json.RawMessage, 5000)
	for i := range raw {
		raw[i], _ = json.Marshal(model.Connection{ID: strconv.Itoa(i), Protocol: "tcp"})
	}
	p := Pages{Snapshot: func(context.Context) ([]json.RawMessage, error) { return raw, nil }}
	get := func(r c.Request) c.Connections {
		data, e := p.Run(context.Background(), "connections.list", r)
		if e != nil {
			t.Fatal(e)
		}
		return data.(c.Connections)
	}
	a := get(c.Request{})
	if len(a.Connections) != 50 || a.Total != 5000 {
		t.Fatal(a)
	}
	raw = raw[1:]
	b := get(c.Request{Since: a.Cursor})
	if b.BaseCursor != a.Cursor || len(b.Removed) != 1 || b.Removed[0] != "0" || len(b.Connections) != 1 || b.Total != 4999 {
		t.Fatal(b)
	}
	if get(c.Request{Offset: 1, Since: b.Cursor}).BaseCursor != "" || get(c.Request{Protocol: "udp", Since: b.Cursor}).Total != 0 || len(get(c.Request{Since: b.Cursor}).Connections) != 0 {
		t.Fatal("cursor")
	}
}
