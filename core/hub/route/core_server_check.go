package route

import (
	"context"
	"encoding/json"
	"io"
	"regexp"
	"time"

	"github.com/metacubex/chi/render"
	"github.com/metacubex/http"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/hub/executor"
	"github.com/metacubex/mihomo/tunnel"
)

var (
	serverCheckSlots  = make(chan struct{}, 2)
	serverCheckID     = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)
	serverCheckDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

const serverCheckTimeout = 5 * time.Second

type serverCheckRequest struct {
	ID string `json:"id"`
	manifestIdentity
}

func readServerCheck(r io.Reader) (req serverCheckRequest, ok bool) {
	d := json.NewDecoder(r)
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return req, false
	}
	seen := make(map[string]bool, 3)
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return req, false
		}
		name, ok := key.(string)
		if !ok || seen[name] {
			return req, false
		}
		seen[name] = true
		var dst any
		switch name {
		case "id":
			dst = &req.ID
		case "revision":
			dst = &req.Revision
		case "sha256":
			dst = &req.SHA256
		default:
			return req, false
		}
		if d.Decode(dst) != nil {
			return req, false
		}
	}
	if _, err := d.Token(); err != nil {
		return req, false
	}
	_, err := d.Token()
	return req, err == io.EOF && serverCheckID.MatchString(req.ID) && req.Revision > 0 && req.Revision < 1<<53 && serverCheckDigest.MatchString(req.SHA256)
}

func serverCheckProxy(req serverCheckRequest) (C.Proxy, bool) {
	// Never wait on configuration work or hold it across the network probe.
	if !routingChange.TryRLock() {
		return nil, false
	}
	defer routingChange.RUnlock()
	installations.Lock()
	defer installations.Unlock()
	if len(installations.pending) != 0 {
		return nil, false
	}
	rev, hash, ok := executor.ActiveManifest()
	if !ok || (manifestIdentity{rev, hash}) != req.manifestIdentity {
		return nil, false
	}
	return loadedCheckProxy(req, tunnel.Proxies()[req.ID], tunnel.Rules(), time.Now().Unix()), true
}

func loadedCheckProxy(req serverCheckRequest, p C.Proxy, rules []C.Rule, now int64) C.Proxy {
	if req.ID == "DIRECT" || req.ID == "REJECT" || p == nil || p.Name() != req.ID {
		return nil
	}
	switch p.Type() {
	case C.Shadowsocks, C.Vmess, C.Vless, C.Hysteria2, C.Trojan, C.Tuic:
	default:
		return nil
	}
	found := false
	for _, rule := range rules {
		r, ok := rule.(*C.CompiledRule)
		if !ok || r.Revision != req.Revision || r.ArtifactSHA256 != req.SHA256 {
			return nil
		}
		if until := r.ExpiresAt[req.ID]; until > 0 && until <= now {
			return nil
		}
		if r.IsDisabled() || r.Primary != r.Adapter() {
			continue
		}
		if r.Primary == req.ID {
			found = true
			continue
		}
		for _, reserve := range r.Fallback {
			if reserve == p {
				found = true
				break
			}
		}
	}
	if !found {
		return nil
	}
	return p
}

func checkManagedServer(w http.ResponseWriter, r *http.Request) {
	serveServerCheck(w, r, probePrimary)
}

func serveServerCheck(w http.ResponseWriter, r *http.Request, probe func(context.Context, C.Proxy, string) bool) {
	ctx, cancel := context.WithTimeout(r.Context(), serverCheckTimeout)
	defer cancel()
	if r.URL.RawQuery != "" || r.URL.ForceQuery || r.URL.EscapedPath() != "/v0/server-check" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	deadline, _ := ctx.Deadline()
	_ = http.NewResponseController(w).SetReadDeadline(deadline)
	req, ok := readServerCheck(http.MaxBytesReader(w, r.Body, 512))
	if !ok || ctx.Err() != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	select {
	case serverCheckSlots <- struct{}{}:
		defer func() { <-serverCheckSlots }()
	default:
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	p, current := serverCheckProxy(req)
	if !current {
		w.WriteHeader(http.StatusConflict)
		return
	}
	if p == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	delay := int64(0)
	var successfulURL string
	for _, host := range probeHosts() {
		if ctx.Err() != nil {
			break
		}
		url := probeURL(host)
		if !p.AliveForTestUrl(url) {
			continue
		}
		attempt, stop := context.WithTimeout(ctx, 3*time.Second)
		start := time.Now()
		success := probe(attempt, p, host) && attempt.Err() == nil
		elapsed := time.Since(start)
		stop()
		if success {
			successfulURL = url
			delay = elapsed.Milliseconds()
			if delay == 0 {
				delay = 1
			}
			break
		}
	}
	if current, ok := serverCheckProxy(req); !ok || current != p || ctx.Err() != nil || delay < 1 || delay > 5000 || !p.AliveForTestUrl(successfulURL) {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	render.JSON(w, r, struct {
		serverCheckRequest
		Delay int64 `json:"delay_ms"`
	}{req, delay})
}
