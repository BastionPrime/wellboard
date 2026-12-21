package route

import (
	"context"
	"net"
	"time"

	"github.com/metacubex/chi/render"
	"github.com/metacubex/http"
	"github.com/metacubex/mihomo/component/ca"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/tunnel"
)

func probeHosts() [2]string { return [2]string{"www.gstatic.com", "cp.cloudflare.com"} }

func probeURL(host string) string { return "https://" + host + "/generate_204" }

func probePrimary(ctx context.Context, p C.Proxy, host string) bool {
	cfg, err := ca.GetTLSConfig(ca.Option{})
	if err != nil {
		return false
	}
	tr := &http.Transport{DisableKeepAlives: true, TLSClientConfig: cfg, DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
		var dst C.Metadata
		if err := dst.SetRemoteAddress(addr); err != nil {
			return nil, err
		}
		return p.DialContext(ctx, &dst)
	}}
	defer tr.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, probeURL(host), nil)
	if err != nil {
		return false
	}
	resp, err := tr.RoundTrip(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusNoContent
}

func primaryExits(ctx context.Context, id manifestIdentity, check func(context.Context, C.Proxy) bool) (int, bool) {
	proxies := tunnel.Proxies()
	seen := map[string]bool{}
	for _, rule := range tunnel.Rules() {
		r, ok := rule.(*C.CompiledRule)
		if !ok || r.Revision != id.Revision || r.ArtifactSHA256 != id.SHA256 {
			return 0, false
		}
		name := r.Adapter()
		if name == "DIRECT" || name == "REJECT" {
			if r.Primary != "" {
				return 0, false
			}
			continue
		}
		if name == "" || name != r.Primary || r.IsDisabled() {
			return 0, false
		}
		p := proxies[name]
		if p == nil || p.Name() != name {
			return 0, false
		}
		switch p.Type() {
		case C.Shadowsocks, C.Vmess, C.Vless, C.Hysteria2, C.Trojan, C.Tuic:
		default:
			return 0, false
		}
		if until := r.ExpiresAt[name]; until > 0 && until <= time.Now().Unix() {
			return 0, false
		}
		if seen[name] {
			continue
		}
		if ctx.Err() != nil || !check(ctx, p) {
			return 0, false
		}
		seen[name] = true
	}
	return len(seen), len(seen) > 0 && ctx.Err() == nil
}

func probeManaged(w http.ResponseWriter, r *http.Request) {
	rev, digest, pending, ok := manifestSnapshot()
	if !ok || len(pending) != 0 || r.URL.RawQuery != "" || r.ContentLength != 0 {
		w.WriteHeader(http.StatusConflict)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	n, ok := primaryExits(ctx, manifestIdentity{rev, digest}, func(ctx context.Context, p C.Proxy) bool {
		for _, host := range probeHosts() {
			attempt, stop := context.WithTimeout(ctx, 3*time.Second)
			success := probePrimary(attempt, p, host)
			stop()
			if success {
				return true
			}
		}
		return false
	})
	after, hash, pending, valid := manifestSnapshot()
	if !ok || !valid || after != rev || hash != digest || len(pending) != 0 || ctx.Err() != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	render.JSON(w, r, map[string]any{"revision": rev, "sha256": digest, "tested": n})
}
