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

type blockedCore struct {
	entered chan Binding
	release chan struct{}
}

func (b blockedCore) Probe(_ context.Context, _ string, bind Binding) Result {
	b.entered <- bind
	<-b.release
	return Result{true, true, true, 1}
}
func TestWANEventPreemptsBusySlots(t *testing.T) {
	b := blockedCore{make(chan Binding, 10), make(chan struct{})}
	defer close(b.release)
	var online atomic.Bool
	online.Store(true)
	m := NewMonitor(b, func(w string) bool { return online.Load() && w == "wan1" })
	events := make(chan struct{}, 1)
	reports := make(chan Card, 10)
	ctx, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	cards := make([]Card, 5)
	cards[4] = Card{ID: "pinned", Binding: Binding{"PIN", "wan1"}}
	go m.Run(ctx, events, func() []Card { return cards }, func(c Card) { reports <- c })
	for i := 0; i < 2; i++ {
		select {
		case bind := <-b.entered:
			if bind.Mode != "AUTO" {
				t.Fatal(bind)
			}
		case <-ctx.Done():
			t.Fatal("no probe")
		}
	}
	online.Store(false)
	events <- struct{}{}
	select {
	case c := <-reports:
		if c.ID != "pinned" || c.Health.State != WANDown {
			t.Fatal(c)
		}
	case <-ctx.Done():
		t.Fatal("event waited for probes")
	}
}
