package tunnel

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/metacubex/mihomo/common/utils"
	C "github.com/metacubex/mihomo/constant"
)

type measuredProxy struct {
	routeProbe
	alive atomic.Bool
	probe func(context.Context, string, utils.IntRanges[uint16]) error
}

func (p *measuredProxy) AliveForTestUrl(url string) bool {
	return url == C.DefaultTestURL && p.alive.Load()
}

func (p *measuredProxy) URLTest(ctx context.Context, url string, status utils.IntRanges[uint16]) (uint16, error) {
	err := p.probe(ctx, url, status)
	p.alive.Store(err == nil)
	return 0, err
}

func TestManagedHealthDial(t *testing.T) {
	a := &measuredProxy{routeProbe: routeProbe{name: "a"}}
	b := &measuredProxy{routeProbe: routeProbe{name: "b", udp: true}}
	direct := &measuredProxy{routeProbe: routeProbe{name: "DIRECT", udp: true}}
	direct.alive.Store(true)
	r := &C.CompiledRule{RouteInfo: C.RouteInfo{Primary: "a"}, HealthCheck204: true, Fallback: []C.Proxy{b, direct}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	check := func(udp bool, want, reason string) {
		t.Helper()
		var cause string
		calls := 0
		got, err := dialRoute(ctx, a, r, udp, &cause, func(c context.Context, p C.Proxy) (string, error) {
			calls++
			if want == "b" {
				if d, _ := c.Deadline(); !d.Equal(deadline) {
					t.Error("skipped proxies consumed part of the dial budget")
				}
			}
			return p.Name(), nil
		}, func(C.Proxy, error) {})
		if got != want || cause != reason || (want == "" && (!errors.Is(err, errNoCandidate) || calls != 0)) || (want != "" && (err != nil || calls != 1)) {
			t.Fatalf("dial = %q, %v, cause %q, attempts %d; want %q, %q", got, err, cause, calls, want, reason)
		}
	}
	var primaryDown atomic.Bool
	a.probe = func(context.Context, string, utils.IntRanges[uint16]) error {
		if primaryDown.Load() {
			return errors.New("synthetic outage")
		}
		return nil
	}
	b.probe = func(context.Context, string, utils.IntRanges[uint16]) error { return nil }
	targets := []managedHealthTarget{{proxy: a}, {proxy: b}}
	check(false, "", "unreachable")
	probeManagedHealth(ctx, targets)
	check(false, "a", "")
	primaryDown.Store(true)
	probeManagedHealth(ctx, targets)
	check(false, "b", "unreachable")
	primaryDown.Store(false)
	probeManagedHealth(ctx, targets)
	check(false, "a", "")
	check(true, "b", "udp_unsupported")
	r.ExpiresAt = map[string]int64{"a": time.Now().Add(-time.Minute).Unix()}
	check(false, "b", "expired")
	r.Fallback = nil
	check(false, "", "")

	r.Fallback, r.ExpiresAt = []C.Proxy{b}, nil
	ctx, cancelDial := context.WithCancel(ctx)
	defer cancelDial()
	calls := 0
	_, err := dialRoute(ctx, a, r, false, nil, func(_ context.Context, p C.Proxy) (string, error) {
		calls++
		// The TCP handler cancels the route when a write may have sent payload.
		cancelDial()
		return "", errors.New("synthetic write failure")
	}, func(C.Proxy, error) {})
	if calls != 1 || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled attempt: calls = %d, error = %v", calls, err)
	}
}

func receiveManagedHealth[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for health probe event")
		var zero T
		return zero
	}
}

func TestManagedHealthActiveVersion(t *testing.T) {
	p, pp, r, sr, rp := proxies, providers, rules, subRules, ruleProviders
	t.Cleanup(func() {
		managedHealth.Lock()
		managedHealth.closed = false
		managedHealth.Unlock()
		UpdateRouting(p, pp, r, sr, rp)
	})

	type event struct {
		name string
		ctx  context.Context
	}
	started := make(chan event, 100)
	finished := make(chan string, 100)
	var active, peak atomic.Int32
	makeVersion := func(n int, expiresAt int64) (map[string]C.Proxy, []C.Rule) {
		table := make(map[string]C.Proxy)
		var backups []C.Proxy
		var deadlines = map[string]int64{}
		for i := 0; i < n; i++ {
			name := fmt.Sprintf("p%d", i)
			p := &measuredProxy{routeProbe: routeProbe{name: name}, probe: func(ctx context.Context, url string, status utils.IntRanges[uint16]) error {
				if url != C.DefaultTestURL || status != nil {
					t.Error("unexpected probe configuration")
				}
				d, ok := ctx.Deadline()
				if !ok || time.Until(d) > 5*time.Second {
					t.Error("probe does not have a bounded deadline")
				}
				count := active.Add(1)
				for old := peak.Load(); count > old && !peak.CompareAndSwap(old, count); old = peak.Load() {
				}
				started <- event{name, ctx}
				<-ctx.Done()
				active.Add(-1)
				finished <- name
				return ctx.Err()
			}}
			table[name] = p
			if i > 0 {
				backups = append(backups, p)
			}
			if i == 0 {
				deadlines[name] = expiresAt
			}
		}
		version := make([]C.Rule, 33)
		for i := range version {
			version[i] = &C.CompiledRule{RouteInfo: C.RouteInfo{Primary: "p0"}, HealthCheck204: true, Fallback: backups, ExpiresAt: deadlines}
		}
		return table, version
	}
	old, oldRules := makeVersion(14, time.Now().Add(-time.Minute).Unix())
	targets := managedHealthTargets(old, oldRules, nil)
	if len(targets) != 14 {
		t.Fatalf("33 rules: got %d probe targets, want 14", len(targets))
	}
	UpdateRouting(old, nil, oldRules, nil, nil)
	seen := make(map[string]bool)
	for i := 0; i < managedHealthWorkers; i++ {
		e := receiveManagedHealth(t, started)
		if e.name == "p0" || seen[e.name] {
			t.Fatalf("expired or duplicated proxy %s", e.name)
		}
		seen[e.name] = true
	}
	next, nextRules := makeVersion(2, time.Now().Add(4*time.Second).Unix())
	UpdateRouting(next, nil, nextRules, nil, nil)
	if len(finished) != managedHealthWorkers {
		t.Fatal("replacement returned before joining old probes")
	}
	var nextEvents []event
	for i := 0; i < 2; i++ {
		e := receiveManagedHealth(t, started)
		if e.name != "p0" && e.name != "p1" {
			t.Fatalf("retired probe started: %s", e.name)
		}
		if d, _ := e.ctx.Deadline(); e.name == "p0" && d.Unix() != nextRules[0].(*C.CompiledRule).ExpiresAt[e.name] {
			t.Fatalf("subscription deadline not propagated: %v", d)
		}
		nextEvents = append(nextEvents, e)
	}
	ShutdownManagedHealth()
	for _, e := range nextEvents {
		if !errors.Is(e.ctx.Err(), context.Canceled) {
			t.Fatalf("shutdown did not cancel %s: %v", e.name, e.ctx.Err())
		}
	}
	if active.Load() != 0 || peak.Load() != managedHealthWorkers || len(started) != 0 {
		t.Fatalf("active = %d, peak = %d, queued = %d", active.Load(), peak.Load(), len(started))
	}
	UpdateRouting(old, nil, oldRules, nil, nil)
	managedHealth.Lock()
	defer managedHealth.Unlock()
	if managedHealth.done != nil {
		t.Fatal("started a probe loop after shutdown")
	}
}
