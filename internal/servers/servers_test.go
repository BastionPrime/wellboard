package servers

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

type mockCore struct {
	running atomic.Int32
	peak    atomic.Int32
	gate    chan struct{}
}

func (c *mockCore) Probe(ctx context.Context, id string, b Binding) Result {
	n := c.running.Add(1)
	defer c.running.Add(-1)
	for p := c.peak.Load(); p < n && !c.peak.CompareAndSwap(p, n); p = c.peak.Load() {
	}
	select {
	case <-ctx.Done():
	case <-c.gate:
	}
	return Result{true, true, true, time.Millisecond}
}
func TestFive(t *testing.T) {
	core := &mockCore{gate: make(chan struct{})}
	m := NewMonitor(core, nil)
	cards := make([]Card, 5)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	ch := m.Check(ctx, cards)
	close(core.gate)
	n := 0
	for c := range ch {
		n++
		if c.Health.State != Up {
			t.Fatal(c)
		}
	}
	if n != 5 || core.peak.Load() > 2 || ctx.Err() != nil {
		t.Fatal(n)
	}
	c := Card{Binding: Binding{"PIN", "wan1"}}
	if m.check(ctx, c).State != WANDown {
		t.Fatal("pin leaked")
	}
	h := Health{}
	for i := 0; i < 3; i++ {
		h = h.observe(Result{}, false)
	}
	if h.State != Down {
		t.Fatal(h)
	}
	r := Result{true, true, true, 1}
	if h.observe(r, false).State != Down || h.observe(r, false).observe(r, false).State != Up {
		t.Fatal("recovery")
	}
	p := Policy{Action: "FALLBACK", Reserve: []string{"b", "c"}}
	states := map[string]State{"a": Down, "b": Up, "c": Up}
	if _, id := p.Select([]string{"a"}, states); id != "b" {
		t.Fatal(id)
	}
	if act, _ := p.Select(nil, nil); act != "BLOCK" {
		t.Fatal(act)
	}
}
