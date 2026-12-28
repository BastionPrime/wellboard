//go:build integration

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

func TestManagedHealthPollingThroughOutage(t *testing.T) {
	const members = 14
	if managedHealthInterval != time.Minute || managedHealthTimeout != 5*time.Second {
		t.Fatal("unexpected polling schedule")
	}
	p, pp, r, sr, rp := proxies, providers, rules, subRules, ruleProviders
	t.Cleanup(func() { UpdateRouting(p, pp, r, sr, rp) })
	type event struct {
		name string
		ctx  context.Context
	}
	events := make(chan event, members*3)
	var recovered atomic.Bool
	table := make(map[string]C.Proxy)
	var backups []C.Proxy
	for i := 0; i < members; i++ {
		name := fmt.Sprintf("vpn%d", i)
		proxy := &measuredProxy{routeProbe: routeProbe{name: name, udp: true}}
		proxy.alive.Store(true)
		proxy.probe = func(ctx context.Context, url string, status utils.IntRanges[uint16]) error {
			if url != C.DefaultTestURL || status != nil {
				t.Error("unexpected probe configuration")
			}
			ok := name == "vpn13" && recovered.Load()
			select {
			case events <- event{name, ctx}:
			case <-ctx.Done():
				return ctx.Err()
			}
			if ok {
				return nil
			}
			return errors.New("synthetic outage")
		}
		table[name] = proxy
		if i > 0 {
			backups = append(backups, proxy)
		}
	}
	version := make([]C.Rule, 33)
	for i := range version {
		version[i] = &C.CompiledRule{RouteInfo: C.RouteInfo{Primary: "vpn0"}, HealthCheck204: true, Fallback: backups}
	}
	start := time.Now()
	UpdateRouting(table, nil, version, nil, nil)
	for round := 0; round < 3; round++ {
		expected := time.Duration(round) * time.Minute
		deadline := time.After(time.Until(start.Add(expected + 15*time.Second)))
		seen := make(map[string]bool)
		for len(seen) < members {
			var e event
			select {
			case e = <-events:
			case <-deadline:
				t.Fatalf("round %d: polled %d/%d", round+1, len(seen), members)
			}
			if time.Since(start) < expected-time.Second || seen[e.name] || table[e.name] == nil {
				t.Fatalf("round %d: early, duplicate or unknown probe %s", round+1, e.name)
			}
			select {
			case <-e.ctx.Done():
			case <-deadline:
				t.Fatalf("round %d: probe did not finish", round+1)
			}
			seen[e.name] = true
		}
		alive := 0
		for _, proxy := range table {
			if proxy.AliveForTestUrl(C.DefaultTestURL) {
				alive++
			}
		}
		t.Logf("round=%d elapsed=%s checked=%d available=%d", round+1, time.Since(start).Round(time.Millisecond), len(seen), alive)
		if round < 2 && alive != 0 || round == 2 && alive != 1 {
			t.Fatal("wrong pool health")
		}
		if round == 0 {
			continue
		}
		for _, udp := range []bool{false, true} {
			attempts := 0
			got, err := dialRoute(context.Background(), table["vpn0"], version[0], udp, nil, func(_ context.Context, target C.Proxy) (string, error) {
				attempts++
				return target.Name(), nil
			}, func(C.Proxy, error) {})
			if round == 1 && (!errors.Is(err, errNoCandidate) || attempts != 0) || round == 2 && (err != nil || attempts != 1 || got != "vpn13") {
				t.Fatalf("udp=%t: got %q with %d attempts, error %v", udp, got, attempts, err)
			}
		}
		recovered.Store(true)
	}
}
