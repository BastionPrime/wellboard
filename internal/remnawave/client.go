// Package remnawave reads public subscription metadata without an admin key.
package remnawave

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/wellboard/wellboard/internal/subscription"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const DefaultPanel = "https://pn.eatmeat.club"

type Client struct {
	Panel     string
	Transport http.RoundTripper
}
type Info struct {
	Status            string
	ExpireAt          time.Time
	TrafficLimitBytes int64
	UsedTrafficBytes  int64
}
type RateLimit struct{ Until time.Time }

func (e RateLimit) Error() string { return "panel rate limited" }

var ErrTemporary = errors.New("panel unavailable or invalid response")

func (c Client) Lookup(ctx context.Context, shortID string) (Info, error) {
	panel := c.Panel
	if panel == "" {
		panel = DefaultPanel
	}
	u, e := url.Parse(panel)
	if e != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || shortID == "" || strings.ContainsAny(shortID, "./?#%") {
		return Info{}, errors.New("invalid subscription endpoint")
	}
	req, e := http.NewRequestWithContext(ctx, "GET", u.JoinPath("api/sub", shortID, "info").String(), nil)
	if e != nil {
		return Info{}, ErrTemporary
	}
	client := http.Client{Transport: c.Transport, Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, e := client.Do(req)
	if e != nil {
		return Info{}, ErrTemporary
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case 429:
		value := resp.Header.Get("Retry-After")
		until, e := http.ParseTime(value)
		if e != nil {
			seconds, e := strconv.ParseUint(value, 10, 32)
			if e != nil {
				seconds = 60
			}
			until = time.Now().Add(time.Duration(seconds) * time.Second)
		}
		return Info{}, RateLimit{until}
	case 410:
		return Info{}, subscription.ErrRemoved
	case 404:
		return Info{}, subscription.ErrNotFound
	case 200:
	default:
		return Info{}, ErrTemporary
	}
	var doc struct {
		Response struct {
			IsFound *bool
			User    Info
		}
	}
	const limit = 1 << 20
	b, e := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if e != nil || len(b) > limit || json.Unmarshal(b, &doc) != nil {
		return Info{}, ErrTemporary
	}
	if doc.Response.IsFound != nil && !*doc.Response.IsFound {
		return Info{}, subscription.ErrRemoved
	}
	info := doc.Response.User
	switch info.Status {
	case "DISABLED", "REVOKED":
		return info, subscription.ErrRevoked
	case "EXPIRED":
		return info, subscription.ErrExpired
	case "ACTIVE", "LIMITED":
		if !info.ExpireAt.IsZero() && !time.Now().Before(info.ExpireAt) {
			return info, subscription.ErrExpired
		}
		return info, nil
	default:
		return Info{}, ErrTemporary
	}
}
