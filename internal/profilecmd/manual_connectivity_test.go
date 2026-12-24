package profilecmd

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/wellboard/wellboard/internal/generator"
	"github.com/wellboard/wellboard/internal/migration"
)

func TestProbeManualInternet(t *testing.T) {
	if probeManualInternet(context.Background(), nil) == nil {
		t.Fatal("accepted nil probe")
	}
	var urls map[string]bool
	for _, tc := range []struct {
		name     string
		failures int
		cancel   bool
	}{
		{name: "two successes", failures: 1}, {name: "two failures", failures: 2}, {name: "parent canceled", cancel: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			var mu sync.Mutex
			seen := map[string]bool{}
			entered := make(chan struct{})
			calls := 0
			err := probeManualInternet(ctx, func(child context.Context, address string) error {
				mu.Lock()
				calls++
				n := calls
				seen[address] = true
				if n == 3 {
					if tc.cancel {
						cancel()
					}
					close(entered)
				}
				mu.Unlock()
				// All three calls must be in flight before any gives a result.
				select {
				case <-entered:
				case <-ctx.Done():
					return ctx.Err()
				case <-child.Done():
					return child.Err()
				}
				if n <= tc.failures {
					return errors.New("synthetic probe failure")
				}
				return nil
			})
			if (err == nil) != (tc.failures < 2 && !tc.cancel) {
				t.Errorf("unexpected success=%t", err == nil)
			}
			mu.Lock()
			defer mu.Unlock()
			if calls != 3 || len(seen) != 3 {
				t.Fatalf("want three parallel calls to distinct URLs; got %d calls and %d URLs", calls, len(seen))
			}
			for address := range seen {
				u, e := url.Parse(address)
				if e != nil || u.Hostname() == "" || u.Scheme != "https" {
					t.Fatal("probe target is not an absolute HTTP URL")
				}
				if urls != nil && !urls[address] {
					t.Fatal("probe targets changed between calls")
				}
			}
			if urls == nil {
				urls = seen
			}
		})
	}
}

func TestCheckManualConnectivity(t *testing.T) {
	policy := strings.Repeat("a", 64)
	want := migration.ManualServicePlan{Recorded: true, Nikki: true, WellBoard: true, NikkiPolicy: policy, NikkiLAN: "br-lan"}
	state := migration.ServicePIDs104{Nikki: 43, NikkiSupervisor: 42, WellBoard: 44, NikkiPolicy: policy, NikkiLAN: "br-lan"}
	failure := errors.New("synthetic connectivity refusal")
	for _, name := range []string{"stable", "initial guard", "final guard", "initial read", "final read", "initial plan drift", "final plan drift", "probe error", "Nikki PID changed", "supervisor PID changed", "WellBoard PID changed"} {
		t.Run(name, func(t *testing.T) {
			var checksBefore, checksAfter, readsBefore, readsAfter, probes int
			err := checkManualConnectivity(context.Background(), want, func() error {
				if probes == 0 {
					checksBefore++
				} else {
					checksAfter++
				}
				if name == "initial guard" && probes == 0 || name == "final guard" && probes != 0 {
					return failure
				}
				return nil
			}, func() (migration.ServicePIDs104, error) {
				if probes == 0 {
					readsBefore++
				} else {
					readsAfter++
				}
				current := state
				if name == "initial read" && probes == 0 || name == "final read" && probes != 0 {
					return migration.ServicePIDs104{}, failure
				}
				if name == "initial plan drift" && probes == 0 {
					current.NikkiLAN = "br-other"
				}
				if probes != 0 {
					switch name {
					case "final plan drift":
						current.NikkiPolicy = strings.Repeat("b", 64)
					case "Nikki PID changed":
						current.Nikki++
					case "supervisor PID changed":
						current.NikkiSupervisor++
					case "WellBoard PID changed":
						current.WellBoard++
					}
				}
				return current, nil
			}, func(context.Context) error {
				if checksBefore == 0 || readsBefore == 0 {
					t.Error("probe started before guard and service snapshot")
				}
				probes++
				if name == "probe error" {
					return failure
				}
				return nil
			})
			if (err == nil) != (name == "stable") {
				t.Errorf("unexpected success=%t", err == nil)
			}
			switch name {
			case "initial guard", "initial read", "initial plan drift":
				if probes != 0 {
					t.Fatal("probe started after preflight refusal")
				}
			default:
				if probes != 1 {
					t.Fatalf("expected one probe, got %d", probes)
				}
			}
			if (name == "stable" || name == "final guard") && checksAfter == 0 {
				t.Error("final guard skipped")
			}
			if name == "stable" && readsAfter == 0 {
				t.Error("final service snapshot skipped")
			}
		})
	}
}

func TestManualProbeSlowThird(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	stopped := make(chan struct{})
	err := probeManualInternet(ctx, func(child context.Context, target string) error {
		if target == manualApple {
			defer close(stopped)
			<-child.Done()
			return child.Err()
		}
		return nil
	})
	if err != nil || ctx.Err() != nil {
		t.Fatal("third site blocked quorum")
	}
	select {
	case <-stopped:
	case <-ctx.Done():
		t.Fatal("third site was not cancelled")
	}
}
func TestManualConnectivityCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	err := checkManualConnectivity(ctx, migration.ManualServicePlan{Recorded: true}, func() error { return nil }, func() (migration.ServicePIDs104, error) { return migration.ServicePIDs104{}, nil }, func(child context.Context) error {
		cancel()
		if child.Err() == nil {
			t.Fatal("detached probe")
		}
		return nil
	})
	if err == nil {
		t.Fatal("cancelled probe accepted")
	}
}

func TestManualProbeResponse(t *testing.T) {
	for _, tc := range []struct {
		name, url    string
		code         int
		body         string
		validTLS, ok bool
	}{
		{"gstatic", generator.HealthCheckURL, 204, "", true, true},
		{"cloudflare", manualCloudflare, 204, "", true, true},
		{"apple", manualApple, 200, manualAppleBody + "\n", true, true},
		{"portal", manualApple, 200, "<html>login</html>", true, false},
		{"unexpected body", manualCloudflare, 204, "x", true, false},
		{"redirect", manualCloudflare, 302, "", true, false},
		{"unverified", manualCloudflare, 204, "", false, false},
		{"oversize", manualApple, 200, manualAppleBody + strings.Repeat(" ", 300), true, false},
		{"wrong endpoint", "https://other.invalid", 204, "", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := &http.Response{StatusCode: tc.code, Body: io.NopCloser(strings.NewReader(tc.body)), TLS: &tls.ConnectionState{}}
			if tc.validTLS {
				resp.TLS.VerifiedChains = [][]*x509.Certificate{{{}}}
			}
			if manualProbeResponse(tc.url, resp) != tc.ok {
				t.Fatal("wrong probe result")
			}
		})
	}
}
func TestManualHTTPSRejectsDNS(t *testing.T) {
	for _, tc := range []dnsAnswer{{TC: true}, {Status: dns.RcodeNameError}, {}, {Answer: []dnsRecord{{Name: "cp.cloudflare.com.", Type: dns.TypeA, Data: "127.0.0.1"}}}, {Answer: []dnsRecord{{Name: "cp.cloudflare.com.", Type: dns.TypeA, Data: "192.168.1.1"}}}, {Answer: []dnsRecord{{Name: "alien.invalid.", Type: dns.TypeA, Data: "8.8.8.8"}}}} {
		called := false
		lookup := func(ctx context.Context, name string, kind uint16) (dnsAnswer, error) {
			called = true
			if name != "cp.cloudflare.com" || kind != dns.TypeA {
				t.Fatal("wrong question")
			}
			return tc, nil
		}
		if manualHTTPS(context.Background(), manualCloudflare, lookup) == nil || !called {
			t.Fatal("invalid DNS accepted")
		}
	}
}

func TestCheckManualPaths(t *testing.T) {
	policy := strings.Repeat("a", 64)
	want := migration.ManualServicePlan{Recorded: true, Nikki: true, WellBoard: true, NikkiPolicy: policy, NikkiLAN: "br-lan"}
	failure := errors.New("synthetic path check failure")
	for _, scenario := range []string{"both paths succeed", "missing LAN probe", "router fails", "LAN fails", "PID changes during LAN", "parent canceled during LAN", "guard fails after LAN"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var mu sync.Mutex
			var calls []string
			routerDone, lanDone, finalGuard := false, false, false
			state := migration.ServicePIDs104{Nikki: 43, NikkiSupervisor: 42, WellBoard: 44, NikkiPolicy: policy, NikkiLAN: "br-lan"}
			guard := func() error {
				mu.Lock()
				defer mu.Unlock()
				if lanDone {
					finalGuard = true
					if scenario == "guard fails after LAN" {
						return failure
					}
				}
				return nil
			}
			read := func() (migration.ServicePIDs104, error) {
				mu.Lock()
				defer mu.Unlock()
				return state, nil
			}
			checkDeadline := func(name string, child context.Context) {
				t.Helper()
				if child == nil {
					t.Errorf("%s probe received a nil context", name)
				} else if deadline, ok := child.Deadline(); !ok || !deadline.After(time.Now()) {
					t.Errorf("%s probe lacks a live deadline", name)
				}
			}
			router := func(child context.Context) error {
				mu.Lock()
				calls = append(calls, "router")
				mu.Unlock()
				checkDeadline("router", child)
				if scenario == "router fails" {
					return failure
				}
				mu.Lock()
				routerDone = true
				mu.Unlock()
				return nil
			}
			lan := func(child context.Context) error {
				checkDeadline("LAN", child)
				mu.Lock()
				defer mu.Unlock()
				calls = append(calls, "lan")
				if !routerDone {
					t.Error("LAN probe ran before router probe succeeded")
				}
				lanDone = true
				switch scenario {
				case "LAN fails":
					return failure
				case "PID changes during LAN":
					state.WellBoard++
				case "parent canceled during LAN":
					cancel()
				}
				return nil
			}
			if scenario == "missing LAN probe" {
				lan = nil
			}
			err := checkManualPaths(ctx, want, guard, read, router, lan)
			mu.Lock()
			defer mu.Unlock()
			if (err == nil) != (scenario == "both paths succeed") {
				t.Errorf("unexpected success=%t", err == nil)
			}
			if scenario == "missing LAN probe" {
				return
			}
			order := "router,lan"
			if scenario == "router fails" {
				order = "router"
			}
			if strings.Join(calls, ",") != order {
				t.Errorf("unexpected probe order: %v", calls)
			}
			if (scenario == "both paths succeed" || scenario == "guard fails after LAN") && !finalGuard {
				t.Error("guard skipped after the LAN probe")
			}
		})
	}
}

func TestManualLANGatewayRefusal(t *testing.T) {
	for _, ip := range []string{"127.0.0.1", "0.0.0.0", "1.1.1.1", "::1", "::ffff:192.168.1.1", "fe80::1", "fd00::1", "169.254.1.1"} {
		if !errors.Is(manualLANInternet(context.Background(), netip.MustParseAddr(ip)), errManualInternet) {
			t.Fatal("accepted invalid gateway")
		}
	}
}

func TestManualClientRoute(t *testing.T) {
	const table = "Iface Destination Gateway Flags RefCnt Use Metric Mask MTU Window IRTT\nwbclient 00000000 0101A8C0 0003 0 0 0 00000000 0 0 0\nwbclient 0001A8C0 00000000 0001 0 0 0 00FFFFFF 0 0 0\n"
	local := netip.MustParsePrefix("192.168.1.23/24")
	gw := netip.MustParseAddr("192.168.1.1")
	if !manualClientRoute([]byte(table), local, gw) {
		t.Fatal("valid route rejected")
	}
	for _, bad := range []string{"", table + table, strings.Replace(table, "wbclient", "eth1", 1), strings.Replace(table, "0101A8C0", "0201A8C0", 1), strings.Replace(table, "0003", "0001", 1), strings.Replace(table, "00FFFFFF", "0000FFFF", 1)} {
		if manualClientRoute([]byte(bad), local, gw) {
			t.Fatal("accepted invalid route")
		}
	}
	if manualClientRoute([]byte(table), local, local.Addr()) || manualClientRoute([]byte(table), netip.Prefix{}, gw) {
		t.Fatal("invalid local address")
	}
}

func TestManualNamespaceProbe(t *testing.T) {
	if os.Getenv("WB_TEST_LAN_PROBE") != "namespace" {
		t.Skip("requires disposable OpenWrt namespace")
	}
	if os.Geteuid() != 0 {
		t.Fatal("requires guest root")
	}
	self, e := os.Readlink("/proc/self/ns/net")
	initial, e2 := os.Readlink("/proc/1/ns/net")
	if e != nil || e2 != nil || self == initial {
		t.Fatal("not a separate network namespace")
	}
	if _, err := os.Stat("/sys/class/net/wbclient"); err != nil {
		t.Fatal("missing guest LAN port")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	gateway := netip.MustParseAddr("192.168.1.1")
	if !manualClientNamespace(gateway) {
		t.Fatal("wrong namespace topology")
	}
	answer, err := routerLookupAt(ctx, gateway, "www.gstatic.com", dns.TypeA)
	if err != nil || answer.TC || answer.Status != dns.RcodeSuccess {
		t.Fatal("gateway DNS failed")
	}
	if ips, err := addressesFor("www.gstatic.com", dns.TypeA, answer.Answer); err != nil || len(ips) == 0 {
		t.Fatal("no A records")
	}
	ok := manualLANInternet(ctx, gateway) == nil
	if ctx.Err() != nil {
		t.Fatal(ctx.Err())
	}
	if !manualClientNamespace(gateway) {
		t.Fatal("namespace topology changed")
	}
	if ok != (os.Getenv("WB_TEST_EXPECT_BLOCKED") != "1") {
		t.Fatal("unexpected namespace HTTPS result")
	}
	fmt.Printf("WB_NAMESPACE dns=true https=%t\n", ok)
}

func TestManualLANProbe(t *testing.T) {
	opt := os.Getenv("WB_TEST_LAN_PROBE")
	if opt == "" {
		t.Skip("requires an opt-in disposable OpenWrt VM")
	}
	if opt != "1" || os.Geteuid() != 0 {
		t.Fatal("requires explicit opt-in and root in a disposable OpenWrt VM")
	}
	if st, err := os.Stat("/etc/openwrt_release"); err != nil || !st.Mode().IsRegular() {
		t.Fatal("OpenWrt release file unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var mu sync.Mutex
	resolved, completed, passed := 0, 0, 0
	lookup := func(c context.Context, host string, kind uint16) (dnsAnswer, error) {
		answer, err := routerLookup(c, host, kind)
		if err == nil && !answer.TC && answer.Status == dns.RcodeSuccess {
			addresses, e := addressesFor(host, kind, answer.Answer)
			if e == nil && len(addresses) > 0 {
				mu.Lock()
				resolved++
				mu.Unlock()
			}
		}
		return answer, err
	}
	ok := probeManualInternet(ctx, func(c context.Context, target string) error {
		err := manualHTTPS(c, target, lookup)
		mu.Lock()
		completed++
		if err == nil {
			passed++
		}
		mu.Unlock()
		return err
	}) == nil
	mu.Lock()
	defer mu.Unlock()
	if ctx.Err() != nil || resolved < 2 || (!ok && (completed != 3 || resolved != 3 || passed != 0)) {
		t.Fatalf("inconclusive probe: DNS=%d completed=%d HTTPS=%d context=%v", resolved, completed, passed, ctx.Err())
	}
	fmt.Printf("WB_LAN dns=%d https=%t\n", resolved, ok)
}
