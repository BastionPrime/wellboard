package main

import (
	"context"
	"encoding/json"
	"github.com/wellboard/wellboard/internal/apply"
	c "github.com/wellboard/wellboard/internal/contracts"
	"github.com/wellboard/wellboard/internal/coreclient"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
	"testing"
	"time"
)

func TestCheckConfirmedServer(t *testing.T) {
	for _, mode := range []string{"ok", "pending", "during", "during_lookup", "uncached", "replaced", "missing", "disabled", "expired", "inactive", "unpinned", "invalid", "busy", "wrongrev"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			v := store.Vault{Root: t.TempDir()}
			sm := apply.NewSafe(v, mock{}, 0)
			p := model.Profile{ID: "p", SchemaVersion: 1, Revision: 1, DefaultAction: model.RouteAction{Kind: "SERVER", TargetID: "s1"}, Servers: []model.ProfileServer{{ID: "s1", Name: "One", Type: "ss", SecretRef: "ref", SubscriptionID: "sub", Disabled: mode == "disabled", Missing: mode == "missing"}}, Subscriptions: []model.Subscription{{ID: "sub", Name: "Feed", URLRef: "url", Enabled: mode != "inactive"}}}
			if mode == "expired" {
				p.Subscriptions[0].ExpiresAt = time.Now().Unix() - 10
			}
			if mode == "missing" {
				p.Servers[0].SecretRef = ""
			}
			b, _ := json.Marshal(p)
			pin := store.Digest([]byte("fixture"))
			change := apply.Change{Plan: apply.Plan{Profile: b, Sources: map[string]string{"s1": pin}}, Blobs: map[string][]byte{pin: []byte("fixture")}}
			if mode == "unpinned" {
				change.Sources = nil
			}
			if e := sm.Bootstrap(change, 1); e != nil {
				t.Fatal(e)
			}
			if e := sm.Recover(); e != nil {
				t.Fatal(e)
			}
			start := func() {
				s, e := sm.Begin(1, change, false)
				if e != nil {
					t.Fatal(e)
				}
				t.Cleanup(func() {
					if err := sm.Decide(s.ID, false); err != nil {
						t.Error(err)
					}
				})
			}
			if mode == "pending" {
				start()
			}
			calls := 0
			id := coreclient.ManifestIdentity{Revision: 1, SHA256: pin}
			f := serverCheck{manager: sm, slots: make(chan struct{}, 2), lookup: func(plan apply.Plan) (coreclient.ManifestIdentity, bool) {
				if plan.Sources["s1"] != pin {
					t.Fatal("wrong source pin")
				}
				got := id
				if mode == "wrongrev" {
					got.Revision = 2
				}
				if mode == "during_lookup" {
					start()
				}
				if mode == "replaced" && calls > 0 {
					got.SHA256 = store.Digest([]byte("other"))
				}
				return got, mode != "uncached"
			}, probe: func(ctx context.Context, name string, got coreclient.ManifestIdentity) (int, error) {
				calls++
				if name != "s1" || got != id {
					t.Fatal("wrong request")
				}
				if mode == "during" {
					start()
				}
				return 27, nil
			}}
			if mode == "busy" {
				f.slots <- struct{}{}
				f.slots <- struct{}{}
			}
			req := c.Request{ID: "s1"}
			if mode == "invalid" {
				req.ID = "unknown"
			}
			got, e := f.Run(ctx, "servers.check", req)
			if mode == "ok" {
				if e != nil || got != (c.Check{DelayMS: 27}) {
					t.Fatal(got, e)
				}
			} else if e == nil || got != nil {
				t.Fatal("accepted", mode)
			}
			if (calls == 1) != (mode == "ok" || mode == "during" || mode == "replaced") {
				t.Fatal("unexpected network call", calls, e)
			}
		})
	}
}
