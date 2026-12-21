package coreclient

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/wellboard/wellboard/internal/model"
)

func (c *Client) SettledManifest(ctx context.Context) (ManifestIdentity, error) {
	var raw json.RawMessage
	if err := c.request(ctx, http.MethodGet, "v0/config", nil, &raw); err != nil {
		return ManifestIdentity{}, err
	}
	var live snapshot
	if !model.StrictJSON(raw, &live) || !live.valid() || len(live.InFlight) != 0 {
		return ManifestIdentity{}, ErrManifestMismatch
	}
	return live.ManifestIdentity, nil
}

func (c *Client) CheckServer(ctx context.Context, id string, want ManifestIdentity) (int, error) {
	if !model.ValidID(id) || !want.valid() {
		return 0, ErrManifestUnknown
	}
	ctx, cancel := context.WithTimeout(ctx, 9*time.Second)
	defer cancel()
	verify := func() error {
		live, err := c.SettledManifest(ctx)
		if err != nil {
			return err
		}
		if live != want {
			return ErrManifestMismatch
		}
		return nil
	}
	if err := verify(); err != nil {
		return 0, err
	}
	body, err := json.Marshal(struct {
		ManifestIdentity
		ID string `json:"id"`
	}{want, id})
	if err != nil {
		return 0, err
	}
	transport := *c.http
	transport.Timeout = 6 * time.Second
	probe := Client{http: &transport}
	var raw json.RawMessage
	if err := probe.request(ctx, http.MethodPost, "v0/server-check", body, &raw); err != nil {
		return 0, err
	}
	var got struct {
		ManifestIdentity
		ID      string `json:"id"`
		DelayMS int    `json:"delay_ms"`
	}
	if !model.StrictJSON(raw, &got) || got.ManifestIdentity != want || got.ID != id || got.DelayMS < 1 || got.DelayMS > 5000 {
		return 0, ErrManifestMismatch
	}
	if err := verify(); err != nil {
		return 0, err
	}
	return got.DelayMS, nil
}
