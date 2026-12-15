// Package coreclient talks only to a local controller over its Unix socket.
package coreclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os/exec"
	"time"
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
	if res.StatusCode/100 != 2 || (path == "v0/config" || path == "v0/config/check") && res.StatusCode != http.StatusNoContent {
		return errors.New("core rejected operation")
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
	return c.request(ctx, http.MethodPut, "v0/config", manifest, nil)
}
