// Package coreclient talks only to a local controller over its Unix socket.
package coreclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os/exec"
	"slices"
	"time"

	"github.com/wellboard/wellboard/internal/model"
)

type Client struct{ http *http.Client }

func New(socket string) *Client { return NewWithPeerCheck(socket, nil) }

// Check the actual Unix connection before sending any HTTP request.
func NewWithPeerCheck(socket string, check func(*net.UnixConn) error) *Client {
	return &Client{&http.Client{Timeout: 4 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, Transport: &http.Transport{IdleConnTimeout: 30 * time.Second, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		conn, err := new(net.Dialer).DialContext(ctx, "unix", socket)
		if err == nil && check != nil {
			if err := check(conn.(*net.UnixConn)); err != nil {
				conn.Close()
				return nil, err
			}
		}
		return conn, err
	}}}}
}

func (c *Client) request(ctx context.Context, method, path string, body []byte, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, "http://localhost/"+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	if path == connectionClosePath {
		// Closing a connection must not replay even on a stale pooled connection.
		req.GetBody = nil
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	ok := res.StatusCode/100 == 2
	if path == "v0/server-check" || path == connectionClosePath {
		ok = res.StatusCode == http.StatusOK
	}
	if path == "v0/config" || path == "v0/config/check" {
		expected := http.StatusNoContent
		if method == http.MethodGet {
			expected = http.StatusOK
		}
		ok = res.StatusCode == expected
	}
	if !ok {
		return &HTTPError{StatusCode: res.StatusCode}
	}
	if out == nil {
		return nil
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, (4<<20)+1))
	if err != nil {
		return err
	}
	if len(b) > 4<<20 {
		return errResponseSize
	}
	if raw, ok := out.(*json.RawMessage); ok {
		*raw = b
		return nil
	}
	return json.Unmarshal(b, out)
}

func (c *Client) DNSQuery(ctx context.Context, name, kind string, out any) error {
	if !model.ValidDomain(name) || kind != "A" && kind != "AAAA" {
		return model.ErrProfile
	}
	return c.request(ctx, http.MethodGet, "dns/query?name="+name+"&type="+kind, nil, out)
}

func (c *Client) Health(ctx context.Context) error {
	var v struct{ Version string }
	if e := c.request(ctx, "GET", "version", nil, &v); e != nil {
		return e
	}
	if v.Version == "" {
		return errors.New("core version missing")
	}
	return nil
}

func (c *Client) Connections(ctx context.Context) ([]json.RawMessage, error) {
	var r struct{ Connections []json.RawMessage }
	err := c.request(ctx, "GET", "v0/connections", nil, &r)
	return r.Connections, err
}

func (c *Client) Reload(ctx context.Context, config []byte) error {
	b, e := json.Marshal(map[string]string{"payload": string(config)})
	if e != nil {
		return e
	}
	return c.request(ctx, "PUT", "configs?force=true", b, nil)
}

func (c *Client) Validate(ctx context.Context, config []byte) error {
	cmd := exec.CommandContext(ctx, "/usr/bin/wellboard-core", "-t", "-f", "-")
	cmd.Stdin = bytes.NewReader(config)
	return cmd.Run()
}

func (c *Client) CheckManifest(ctx context.Context, manifest []byte) error {
	return c.request(ctx, http.MethodPost, "v0/config/check", manifest, nil)
}
func (c *Client) ApplyManifest(ctx context.Context, manifest []byte) error {
	err := c.request(ctx, http.MethodPut, "v0/config", manifest, nil)
	var rejection *HTTPError
	if err == nil || errors.As(err, &rejection) && (rejection.StatusCode == 400 || rejection.StatusCode == 422) {
		return err
	}
	// PUT may have committed even if the response was lost. Never replay it blindly.
	if e := c.VerifyManifest(ctx, manifest); e != nil {
		return errors.Join(err, e)
	}
	return nil
}

type HTTPError struct{ StatusCode int }

func (e *HTTPError) Error() string { return fmt.Sprintf("core HTTP %d", e.StatusCode) }

type ManifestIdentity struct {
	Revision uint64 `json:"revision"`
	SHA256   string `json:"sha256"`
}

var (
	errResponseSize        = errors.New("invalid core response size")
	ErrManifestUnavailable = errors.New("core manifest read unavailable")
	ErrManifestMismatch    = errors.New("active core manifest mismatch")
	ErrManifestUnknown     = errors.New("active core manifest unknown")
)

func (id ManifestIdentity) valid() bool {
	if id.Revision == 0 || id.Revision >= 1<<53 || len(id.SHA256) != 64 {
		return false
	}
	for _, ch := range id.SHA256 {
		if !(ch >= '0' && ch <= '9' || ch >= 'a' && ch <= 'f') {
			return false
		}
	}
	return true
}

func Identify(manifest []byte) (ManifestIdentity, bool) {
	var id ManifestIdentity
	err := json.Unmarshal(manifest, &id)
	return id, err == nil && id.valid()
}

type snapshot struct {
	ManifestIdentity
	InFlight []ManifestIdentity `json:"in_flight"`
}

func (s snapshot) valid() bool {
	if !s.ManifestIdentity.valid() || s.InFlight == nil {
		return false
	}
	for _, id := range s.InFlight {
		if !id.valid() {
			return false
		}
	}
	return true
}

func (c *Client) VerifyManifest(ctx context.Context, manifest []byte) error {
	want, ok := Identify(manifest)
	if !ok {
		return ErrManifestUnknown
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	var previous ManifestIdentity
	// Health can rely on a PUT receipt only if no response supplied evidence.
	unavailable := true
	unknown := func(err error) error {
		if unavailable {
			return errors.Join(ErrManifestUnknown, ErrManifestUnavailable, err)
		}
		return errors.Join(ErrManifestUnknown, err)
	}
	delay := 50 * time.Millisecond
	for i := 0; ; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				return unknown(ctx.Err())
			case <-time.After(delay):
			}
			delay = min(2*delay, 400*time.Millisecond)
		}
		attempt, stop := context.WithTimeout(ctx, 600*time.Millisecond)
		var raw json.RawMessage
		err := c.request(attempt, http.MethodGet, "v0/config", nil, &raw)
		stop()
		var got snapshot
		if err == nil || errors.Is(err, errResponseSize) {
			unavailable = false
		}
		if err != nil || !model.StrictJSON(raw, &got) || !got.valid() {
			previous = ManifestIdentity{}
			if i >= 8 {
				return unknown(err)
			}
			continue
		}
		if got.ManifestIdentity == want {
			return nil
		}
		if slices.Contains(got.InFlight, want) {
			previous = ManifestIdentity{}
			continue
		}
		if i >= 8 && previous == got.ManifestIdentity {
			return ErrManifestMismatch
		}
		previous = got.ManifestIdentity
	}
}

func (c *Client) ProbeExits(ctx context.Context, revision uint64) error {
	if revision == 0 {
		return ErrManifestUnknown
	}
	ctx, cancel := context.WithTimeout(ctx, 17*time.Second)
	defer cancel()
	transport := *c.http
	transport.Timeout = 17 * time.Second
	probe := Client{http: &transport}
	var raw json.RawMessage
	var got struct {
		ManifestIdentity
		Tested int `json:"tested"`
	}
	if err := probe.request(ctx, http.MethodPost, "v0/probe", nil, &raw); err != nil {
		return err
	}
	if !model.StrictJSON(raw, &got) || !got.ManifestIdentity.valid() || got.Revision != revision || got.Tested < 1 {
		return ErrManifestMismatch
	}
	if err := c.request(ctx, http.MethodGet, "v0/config", nil, &raw); err != nil {
		return err
	}
	var live snapshot
	if !model.StrictJSON(raw, &live) || !live.valid() || len(live.InFlight) != 0 || live.ManifestIdentity != got.ManifestIdentity {
		return ErrManifestMismatch
	}
	return nil
}
