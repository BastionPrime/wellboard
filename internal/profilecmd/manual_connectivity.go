package profilecmd

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/miekg/dns"
	"github.com/wellboard/wellboard/internal/generator"
	"github.com/wellboard/wellboard/internal/migration"
)

const (
	manualCloudflare = "https://cp.cloudflare.com/generate_204"
	manualApple      = "https://captive.apple.com/hotspot-detect.html"
	manualAppleBody  = "<HTML><HEAD><TITLE>Success</TITLE></HEAD><BODY>Success</BODY></HTML>"
)

var errManualInternet = errors.New("router connectivity not confirmed")

func probeManualInternet(ctx context.Context, test func(context.Context, string) error) error {
	if ctx == nil || test == nil || ctx.Err() != nil {
		return errManualInternet
	}
	targets := [...]string{generator.HealthCheckURL, manualCloudflare, manualApple}
	results := make(chan bool, len(targets))
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for _, target := range targets {
		go func(address string) { results <- test(ctx, address) == nil }(target)
	}
	successes := 0
	for range targets {
		select {
		case <-ctx.Done():
			return errManualInternet
		case ok := <-results:
			if ok {
				successes++
				if successes == 2 && ctx.Err() == nil {
					return nil
				}
			}
		}
	}
	return errManualInternet
}

func manualProbeResponse(target string, resp *http.Response) bool {
	if resp == nil || resp.Body == nil || resp.TLS == nil || len(resp.TLS.VerifiedChains) == 0 {
		return false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 257))
	if err != nil || len(body) > 256 {
		return false
	}
	switch target {
	case generator.HealthCheckURL, manualCloudflare:
		return resp.StatusCode == http.StatusNoContent && len(body) == 0
	case manualApple:
		return resp.StatusCode == http.StatusOK && bytes.Equal(bytes.TrimSpace(body), []byte(manualAppleBody))
	}
	return false
}

func manualHTTPS(ctx context.Context, target string, lookup dnsLookup) error {
	if lookup == nil || (target != generator.HealthCheckURL && target != manualCloudflare && target != manualApple) {
		return errManualInternet
	}
	ctx, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return errManualInternet
	}
	req.Header.Set("Cache-Control", "no-cache")
	host := req.URL.Hostname()
	answer, err := lookup(ctx, host, dns.TypeA)
	if err != nil || answer.TC || answer.Status != dns.RcodeSuccess || ctx.Err() != nil {
		return errManualInternet
	}
	addresses, err := addressesFor(host, dns.TypeA, answer.Answer)
	if err != nil || len(addresses) == 0 || len(addresses) > 64 {
		return errManualInternet
	}
	for _, item := range addresses {
		ip := item.ip
		if !ip.Is4() || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.As4()[0] == 0 || ip.As4()[0] >= 240 {
			return errManualInternet
		}
	}
	transport := &http.Transport{DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 16384, TLSHandshakeTimeout: 3 * time.Second, ResponseHeaderTimeout: 3 * time.Second, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
		DialContext: func(dialCtx context.Context, network, addr string) (net.Conn, error) {
			if addr != net.JoinHostPort(host, "443") {
				return nil, errManualInternet
			}
			dialer := net.Dialer{Timeout: 1800 * time.Millisecond}
			for _, item := range addresses[:min(len(addresses), 3)] {
				conn, e := dialer.DialContext(dialCtx, "tcp4", net.JoinHostPort(item.ip.String(), "443"))
				if e == nil {
					return conn, nil
				}
				if dialCtx.Err() != nil {
					break
				}
			}
			return nil, errManualInternet
		}}
	defer transport.CloseIdleConnections()
	client := http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return errManualInternet
	}
	defer resp.Body.Close()
	if !manualProbeResponse(target, resp) || ctx.Err() != nil {
		return errManualInternet
	}
	return nil
}

func manualRouterInternet(ctx context.Context) error {
	return probeManualInternet(ctx, func(c context.Context, address string) error { return manualHTTPS(c, address, routerLookup) })
}

func manualClientRoute(raw []byte, local netip.Prefix, gateway netip.Addr) bool {
	if !gateway.Is4() || !gateway.IsPrivate() || !local.Addr().Is4() || !local.Addr().IsPrivate() || local.Bits() < 8 || local.Bits() > 30 || !local.Contains(gateway) || local.Addr() == gateway {
		return false
	}
	addr := gateway.As4()
	want := uint64(binary.LittleEndian.Uint32(addr[:]))
	network := local.Masked().Addr().As4()
	subnet := uint64(binary.LittleEndian.Uint32(network[:]))
	var mask [4]byte
	binary.BigEndian.PutUint32(mask[:], ^uint32(0)<<(32-local.Bits()))
	def, direct := false, false
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[0], "Iface") {
		return false
	}
	for _, line := range lines[1:] {
		f := strings.Fields(line)
		if len(f) != 11 || f[0] != "wbclient" {
			return false
		}
		dst, e1 := strconv.ParseUint(f[1], 16, 32)
		gw, e2 := strconv.ParseUint(f[2], 16, 32)
		flags, e3 := strconv.ParseUint(f[3], 16, 16)
		bits, e4 := strconv.ParseUint(f[7], 16, 32)
		if e1 != nil || e2 != nil || e3 != nil || e4 != nil {
			return false
		}
		switch {
		case dst == 0 && bits == 0 && gw == want && flags == 3:
			def = true
		case dst == subnet && bits == uint64(binary.LittleEndian.Uint32(mask[:])) && gw == 0 && flags == 1:
			direct = true
		default:
			return false
		}
	}
	return def && direct
}

func manualClientNamespace(gateway netip.Addr) bool {
	self, e := os.Readlink("/proc/self/ns/net")
	initial, e2 := os.Readlink("/proc/1/ns/net")
	if e != nil || e2 != nil || self == initial {
		return false
	}
	links, e := net.Interfaces()
	if e != nil || len(links) != 2 {
		return false
	}
	var local netip.Prefix
	for _, link := range links {
		if link.Flags&net.FlagLoopback != 0 {
			continue
		}
		if link.Name != "wbclient" || link.Flags&net.FlagUp == 0 {
			return false
		}
		addrs, err := link.Addrs()
		if err != nil {
			return false
		}
		for _, addr := range addrs {
			prefix, err := netip.ParsePrefix(addr.String())
			if err != nil {
				return false
			}
			if prefix.Addr().Is4() {
				if local.IsValid() {
					return false
				}
				local = prefix
			}
		}
	}
	raw, e := os.ReadFile("/proc/net/route")
	return e == nil && manualClientRoute(raw, local, gateway)
}

func manualLANInternet(ctx context.Context, gateway netip.Addr) error {
	if !gateway.Is4() || !gateway.IsPrivate() || !manualClientNamespace(gateway) {
		return errManualInternet
	}
	lookup := func(c context.Context, host string, kind uint16) (dnsAnswer, error) {
		return routerLookupAt(c, gateway, host, kind)
	}
	if err := probeManualInternet(ctx, func(c context.Context, address string) error { return manualHTTPS(c, address, lookup) }); err != nil {
		return err
	}
	if !manualClientNamespace(gateway) {
		return errManualInternet
	}
	return nil
}

func checkManualConnectivity(ctx context.Context, want migration.ManualServicePlan, guard func() error, read func() (migration.ServicePIDs104, error), probe func(context.Context) error) error {
	return checkConnectivityWindow(ctx, want, guard, read, probe)
}

func checkManualPaths(ctx context.Context, want migration.ManualServicePlan, guard func() error, read func() (migration.ServicePIDs104, error), router, lan func(context.Context) error) error {
	if ctx == nil || ctx.Err() != nil || router == nil || lan == nil || guard == nil || read == nil {
		return errManualInternet
	}
	return checkConnectivityWindow(ctx, want, guard, read, router, lan)
}

func checkConnectivityWindow(ctx context.Context, want migration.ManualServicePlan, guard func() error, read func() (migration.ServicePIDs104, error), probes ...func(context.Context) error) error {
	if ctx == nil || ctx.Err() != nil || len(probes) == 0 {
		return errManualInternet
	}
	var result error
	err := observeManualServices(want, guard, read, func() {
		for _, probe := range probes {
			if probe == nil || ctx.Err() != nil || guard() != nil {
				result = errManualInternet
				return
			}
			window, cancel := context.WithTimeout(ctx, 12*time.Second)
			failure := probe(window) != nil || window.Err() != nil
			cancel()
			if failure {
				result = errManualInternet
				return
			}
		}
	})
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return errManualInternet
	}
	return result
}
