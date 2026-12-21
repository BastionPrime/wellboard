package tunnel

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	C "github.com/metacubex/mihomo/constant"
	"net"
	"strings"
	"syscall"
	"testing"
	"time"
)

type routeProbe struct {
	C.Proxy
	name string
	udp  bool
}

func (p routeProbe) Name() string     { return p.name }
func (p routeProbe) SupportUDP() bool { return p.udp }
func TestOrderedRoute(t *testing.T) {
	a := routeProbe{name: "a"}
	b := routeProbe{name: "b", udp: true}
	direct := routeProbe{name: "DIRECT", udp: true}
	for _, tc := range []struct {
		name, alive, want string
		udp, allowDirect  bool
	}{
		{"primary", "a", "a", false, true}, {"backup", "b", "a,b", false, true}, {"closed", "", "a,b", false, false}, {"explicit-direct", "DIRECT", "a,b,DIRECT", false, true}, {"udp", "b", "b", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &C.CompiledRule{RouteInfo: C.RouteInfo{Primary: "a"}, Fallback: []C.Proxy{b}}
			if tc.allowDirect {
				r.Fallback = append(r.Fallback, direct)
			}
			var calls []string
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			actual, err := dialRoute(ctx, a, r, tc.udp, nil, func(c context.Context, p C.Proxy) (string, error) {
				calls = append(calls, p.Name())
				if p.Name() == tc.alive {
					return p.Name(), nil
				}
				return "", errors.New("down")
			}, func(C.Proxy, error) {})
			if (err == nil) != (tc.alive != "") || actual != tc.alive || strings.Join(calls, ",") != tc.want {
				t.Fatalf("%q %v %v", actual, calls, err)
			}
		})
	}
}
func TestOrderedDeadlineAndCancellation(t *testing.T) {
	a := routeProbe{name: "a"}
	b := routeProbe{name: "b"}
	r := &C.CompiledRule{RouteInfo: C.RouteInfo{Primary: "a"}, Fallback: []C.Proxy{b}}
	for _, stop := range []bool{false, true} {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		calls := 0
		_, err := dialRoute(ctx, a, r, false, nil, func(c context.Context, p C.Proxy) (bool, error) {
			calls++
			if p.Name() == "b" {
				return true, nil
			}
			d, _ := c.Deadline()
			outer, _ := ctx.Deadline()
			if !d.Before(outer) {
				t.Error("no time left for backup")
			}
			if stop {
				cancel()
			}
			return false, context.DeadlineExceeded
		}, func(C.Proxy, error) {})
		cancel()
		if stop && (calls != 1 || !errors.Is(err, context.Canceled)) || !stop && (calls != 2 || err != nil) {
			t.Fatalf("calls %d, err %v", calls, err)
		}
	}
}

func TestRouteExpiry(t *testing.T) {
	a, b, direct := routeProbe{name: "a", udp: true}, routeProbe{name: "b", udp: true}, routeProbe{name: "DIRECT", udp: true}
	now := time.Now().Unix()
	for _, tc := range []struct {
		name      string
		deadlines map[string]int64
		backups   []C.Proxy
		want      string
	}{
		{"no deadline", map[string]int64{"a": 0}, nil, "a"},
		{"still valid", map[string]int64{"a": now + 3600}, nil, "a"},
		{"at deadline", map[string]int64{"a": now}, nil, ""},
		{"only primary expired", map[string]int64{"a": now - 1}, []C.Proxy{b}, "b"},
		{"all expired", map[string]int64{"a": now - 1, "b": now}, []C.Proxy{b}, ""},
		{"explicit terminal", map[string]int64{"a": now - 1, "b": now}, []C.Proxy{b, direct}, "DIRECT"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &C.CompiledRule{RouteInfo: C.RouteInfo{Primary: "a"}, ExpiresAt: tc.deadlines, Fallback: tc.backups}
			for _, udp := range []bool{false, true} {
				calls := 0
				got, err := dialRoute(context.Background(), a, r, udp, nil, func(ctx context.Context, p C.Proxy) (string, error) {
					calls++
					if deadline := tc.deadlines[p.Name()]; deadline != 0 {
						d, ok := ctx.Deadline()
						if !ok || d.Unix() != deadline {
							t.Fatal("deadline not propagated")
						}
					}
					return p.Name(), nil
				}, func(C.Proxy, error) {})
				if got != tc.want || tc.want == "" && (calls != 0 || !errors.Is(err, errNoCandidate)) || tc.want != "" && (calls != 1 || err != nil) {
					t.Fatalf("udp=%v got %s calls %d err %v", udp, got, calls, err)
				}
			}
		})
	}
}

func TestFirstFailure(t *testing.T) {
	a, b, c := routeProbe{name: "a"}, routeProbe{name: "b", udp: true}, routeProbe{name: "c", udp: true}
	r := &C.CompiledRule{RouteInfo: C.RouteInfo{Primary: "a"}, Fallback: []C.Proxy{b, c}}
	for _, tc := range []struct {
		err  error
		want string
	}{
		{nil, ""}, {syscall.ECONNREFUSED, "refused"}, {syscall.ENETUNREACH, "unreachable"}, {context.DeadlineExceeded, "timeout"},
		{&net.DNSError{Err: "hidden"}, "dns"}, {x509.UnknownAuthorityError{}, "certificate"}, {errNoCandidate, "expired"}, {errors.New("private data: connection refused"), "connect_failed"},
	} {
		tc := tc
		t.Run("primary-"+tc.want, func(t *testing.T) {
			t.Parallel()
			var reason string
			actual, err := dialRoute(context.Background(), a, r, false, &reason, func(ctx context.Context, p C.Proxy) (string, error) {
				switch p.Name() {
				case "a":
					if tc.err != nil {
						return "", fmt.Errorf("private endpoint: %w", tc.err)
					}
				case "b":
					return "", syscall.EHOSTUNREACH
				}
				return p.Name(), nil
			}, func(C.Proxy, error) {})
			if err != nil || reason != tc.want || (tc.err == nil && actual != "a") || (tc.err != nil && actual != "c") {
				t.Fatal(actual, reason, err)
			}
		})
	}
	var reason string
	actual, err := dialRoute(context.Background(), a, r, true, &reason, func(_ context.Context, p C.Proxy) (string, error) { return p.Name(), nil }, func(C.Proxy, error) {})
	if err != nil || actual != "b" || reason != "udp_unsupported" {
		t.Fatal(actual, reason, err)
	}
}
