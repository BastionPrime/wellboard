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
	"time"

	"github.com/wellboard/wellboard/internal/model"
)

type Client struct{ http *http.Client }

func New(socket string) *Client {
	return &Client{&http.Client{Timeout: 4 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, Transport: &http.Transport{IdleConnTimeout: 30 * time.Second, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, "unix", socket)
	}}}}
}

func (c *Client) request(ctx context.Context, method, path string, body []byte, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, "http://localhost/"+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	ok := res.StatusCode/100 == 2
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
	if err != nil || len(b) > 4<<20 {
		return errors.New("invalid core response size")
	}
	return json.Unmarshal(b, out)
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
	err := c.request(ctx, "GET", "connections", nil, &r)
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
	if e := c.VerifyManifest(context.WithoutCancel(ctx), manifest); e != nil {
		return errors.Join(err, e)
	}
	return nil
}

type HTTPError struct{ StatusCode int }

func (e *HTTPError) Error() string { return fmt.Sprintf("core HTTP %d", e.StatusCode) }

type identity struct {
	Revision uint64 `json:"revision"`
	SHA256   string `json:"sha256"`
}

var (
	ErrManifestMismatch = errors.New("active core manifest mismatch")
	ErrManifestUnknown  = errors.New("active core manifest unknown")
)

func (id identity) valid() bool {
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

func (c *Client) VerifyManifest(ctx context.Context, manifest []byte) error {
	var want, previous identity
	if json.Unmarshal(manifest, &want) != nil || !want.valid() {
		return ErrManifestUnknown
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	// GET can overtake artifact reads before the executor lock. Require two
	// identical, valid observations at the end of the window, not a stale GET.
	const attempts = 7
	delay := 50 * time.Millisecond
	for i := 0; i < attempts; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				return errors.Join(ErrManifestUnknown, ctx.Err())
			case <-time.After(delay):
			}
			delay = min(2*delay, 800*time.Millisecond)
		}
		attempt, stop := context.WithTimeout(ctx, 600*time.Millisecond)
		var raw json.RawMessage
		err := c.request(attempt, http.MethodGet, "v0/config", nil, &raw)
		stop()
		var got identity
		if err != nil || !model.StrictJSON(raw, &got) || !got.valid() {
			previous = identity{}
			if i == attempts-1 {
				return errors.Join(ErrManifestUnknown, err)
			}
			continue
		}
		if got == want {
			return nil
		}
		if i == attempts-1 && previous == got {
			return ErrManifestMismatch
		}
		previous = got
	}
	return ErrManifestUnknown
}
