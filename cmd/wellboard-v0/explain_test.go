package main

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/wellboard/wellboard/internal/apply"
	c "github.com/wellboard/wellboard/internal/contracts"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
	"testing"
)

func TestExplainSnapshot(t *testing.T) {
	v := store.Vault{Root: t.TempDir()}
	sm := apply.NewSafe(v, mock{}, 0)
	b, _ := json.Marshal(model.Profile{ID: "profile", Revision: 1, SchemaVersion: 1, DefaultAction: model.RouteAction{Kind: "DIRECT"}})
	change := apply.Change{Plan: apply.Plan{Profile: b}}
	if sm.Bootstrap(change, 1) != nil || sm.Recover() != nil {
		t.Fatal("bootstrap")
	}
	calls := 0
	f := routeForecast{manager: sm, invoke: func(ctx context.Context, op string, in, out any) error {
		calls++
		if op != "explain" {
			t.Fatal(op)
		}
		_, err := sm.Begin(1, change, false)
		return err
	}}
	for i := 0; i < 2; i++ {
		_, err := f.Run(context.Background(), "routes.explain", c.Request{Destination: "example.org"})
		if !errors.Is(err, c.ErrConflict) {
			t.Fatal("stale forecast", err)
		}
	}
	if calls != 1 || sm.Decide(sm.Status().ID, false) != nil {
		t.Fatal("pending forecast or rollback")
	}
}
