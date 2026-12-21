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

func TestConnectionFamily(t *testing.T) {
	p := Pages{Snapshot: func(context.Context) ([]json.RawMessage, error) {
		return []json.RawMessage{json.RawMessage(`{"id":"a","family":4,"protocol":"tcp"}`), json.RawMessage(`{"id":"b","family":6,"protocol":"tcp","action":"SERVER","failure_action":"FALLBACK","failure_reason":"timeout","server_id":"exit-b"}`)}, nil
	}}
	data, err := p.Run(context.Background(), "connections.list", c.Request{Family: 6})
	if err != nil {
		t.Fatal(err)
	}
	page := data.(c.Connections)
	if page.Total != 1 || page.Connections[0].ID != "b" || page.Connections[0].ServerID != "exit-b" || page.Connections[0].FailureAction != "FALLBACK" || page.Connections[0].FailureReason != "timeout" {
		t.Fatal("wrong family or missing failover")
	}
}

func TestSocketNetworkDelta(t *testing.T) {
	calls := 0
	current := map[string][]string{"eth1": {"wan"}}
	pages := Pages{Networks: func(context.Context) map[string][]string { calls++; return current }, Snapshot: func(context.Context) ([]json.RawMessage, error) {
		return []json.RawMessage{json.RawMessage(`{"id":"a","protocol":"tcp","socket_interface":"eth1","interface_source":"bound"}`), json.RawMessage(`{"id":"b","protocol":"tcp","socket_interface":"eth1","interface_source":"local_address"}`), json.RawMessage(`{"id":"c","protocol":"udp","socket_interface":"eth1","socket_networks":["invented"]}`)}, nil
	}}
	fetch := func(since string) c.Connections {
		t.Helper()
		data, e := pages.Run(context.Background(), "connections.list", c.Request{Since: since})
		if e != nil {
			t.Fatal(e)
		}
		return data.(c.Connections)
	}
	a := fetch("")
	if calls != 1 || len(a.Connections) != 3 || a.Connections[0].SocketNetworks[0] != "wan" || a.Connections[0].WAN != "" || len(a.Connections[2].SocketNetworks) != 0 {
		t.Fatal(a)
	}
	b := fetch(a.Cursor)
	if len(b.Connections) != 0 {
		t.Fatal(b)
	}
	current = map[string][]string{"eth1": {"wan", "wan6"}}
	d := fetch(b.Cursor)
	if len(d.Connections) != 2 || len(d.Connections[1].SocketNetworks) != 2 || d.Connections[1].WAN != "" {
		t.Fatal(d)
	}
	current = nil
	e := fetch(d.Cursor)
	if len(e.Connections) != 2 || len(e.Connections[0].SocketNetworks) != 0 || e.Connections[0].SocketInterface != "eth1" {
		t.Fatal(e)
	}
}

func TestEgressNetwork(t *testing.T) {
	p := Pages{Networks: func(context.Context) map[string][]string {
		return map[string][]string{"eth1": {"wan"}, "eth2": {"wanb"}}
	}, Snapshot: func(context.Context) ([]json.RawMessage, error) {
		return []json.RawMessage{json.RawMessage(`{"id":"a","protocol":"tcp","socket_interface":"eth1","interface_source":"local_address","egress_interface":"eth2"}`)}, nil
	}}
	data, err := p.Run(context.Background(), "connections.list", c.Request{})
	if err != nil {
		t.Fatal(err)
	}
	row := data.(c.Connections).Connections[0]
	if len(row.SocketNetworks) != 1 || row.SocketNetworks[0] != "wan" || len(row.EgressNetworks) != 1 || row.EgressNetworks[0] != "wanb" || row.WAN != "" {
		t.Fatal("network attribution mixed up")
	}
}

func TestObservedUDPEgressNetworks(t *testing.T) {
	networks := map[string][]string{"pppoe-wan": {"wan"}}
	pages := Pages{Networks: func(context.Context) map[string][]string { return networks }, Snapshot: func(context.Context) ([]json.RawMessage, error) {
		return []json.RawMessage{json.RawMessage(`{"id":"udp1","protocol":"udp","egress_interface":"pppoe-wan","egress_networks":["invented"],"socket_interface":"eth2","interface_source":"bound"}`)}, nil
	}}
	fetch := func(since string) c.Connections {
		data, e := pages.Run(context.Background(), "connections.list", c.Request{Since: since})
		if e != nil {
			t.Fatal(e)
		}
		return data.(c.Connections)
	}
	first := fetch("")
	row := first.Connections[0]
	if row.WAN != "" || len(row.SocketNetworks) != 0 || len(row.EgressNetworks) != 1 || row.EgressNetworks[0] != "wan" {
		t.Fatal(row)
	}
	networks = nil
	last := fetch(first.Cursor)
	if len(last.Connections) != 1 || len(last.Connections[0].EgressNetworks) != 0 || last.Connections[0].EgressInterface != "pppoe-wan" {
		t.Fatal(last)
	}
}
