package tunnel

import (
	"context"
	"sync"
	"time"

	C "github.com/metacubex/mihomo/constant"
)

const (
	managedHealthInterval = 60 * time.Second
	managedHealthTimeout  = 5 * time.Second
	managedHealthWorkers  = 4
)

type managedHealthTarget struct {
	proxy     C.Proxy
	expiresAt int64
}

// Serialize routing replacements and shutdown without holding configMux while joining probes.
var managedHealth struct {
	sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
	closed bool
}

func isManagedHealthProxy(p C.Proxy) bool {
	return p != nil && p.Name() != "DIRECT" && p.Name() != "REJECT"
}

func managedHealthTargets(proxies map[string]C.Proxy, rules []C.Rule, subRules map[string][]C.Rule) []managedHealthTarget {
	seen := make(map[string]bool)
	var targets []managedHealthTarget
	addRules := func(rules []C.Rule) {
		for _, rule := range rules {
			r, ok := rule.(*C.CompiledRule)
			if !ok || !r.HealthCheck204 || len(r.Fallback) == 0 {
				continue
			}
			add := func(p C.Proxy) {
				if isManagedHealthProxy(p) && !seen[p.Name()] {
					seen[p.Name()] = true
					targets = append(targets, managedHealthTarget{p, r.ExpiresAt[p.Name()]})
				}
			}
			add(proxies[r.Primary])
			for _, p := range r.Fallback {
				add(p)
			}
		}
	}
	addRules(rules)
	for _, rules := range subRules {
		addRules(rules)
	}
	return targets
}

func startManagedHealth(proxies map[string]C.Proxy, rules []C.Rule, subRules map[string][]C.Rule) {
	if managedHealth.closed {
		return
	}
	targets := managedHealthTargets(proxies, rules, subRules)
	if len(targets) == 0 {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	managedHealth.cancel, managedHealth.done = cancel, done
	go func() {
		defer close(done)
		ticker := time.NewTicker(managedHealthInterval)
		defer ticker.Stop()
		for ctx.Err() == nil {
			probeManagedHealth(ctx, targets)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

func stopManagedHealth() {
	if managedHealth.cancel != nil {
		managedHealth.cancel()
		<-managedHealth.done
		managedHealth.cancel, managedHealth.done = nil, nil
	}
}

// ShutdownManagedHealth cancels and joins the active probe loop and prevents new loops.
func ShutdownManagedHealth() {
	managedHealth.Lock()
	defer managedHealth.Unlock()
	managedHealth.closed = true
	stopManagedHealth()
}

func probeManagedHealth(ctx context.Context, targets []managedHealthTarget) {
	var workers sync.WaitGroup
	for worker := 0; worker < managedHealthWorkers && worker < len(targets); worker++ {
		workers.Add(1)
		go func(worker int) {
			defer workers.Done()
			for i := worker; i < len(targets) && ctx.Err() == nil; i += managedHealthWorkers {
				target := targets[i]
				deadline := time.Now().Add(managedHealthTimeout)
				if target.expiresAt > 0 {
					until := time.Unix(target.expiresAt, 0)
					if until.Before(deadline) {
						deadline = until
					}
				}
				probeCtx, cancel := context.WithDeadline(ctx, deadline)
				if probeCtx.Err() == nil {
					_, _ = target.proxy.URLTest(probeCtx, C.DefaultTestURL, nil)
				}
				cancel()
			}
		}(worker)
	}
	workers.Wait()
}
