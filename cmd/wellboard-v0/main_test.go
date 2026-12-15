package main

import (
	"context"
	"encoding/json"
	"github.com/wellboard/wellboard/internal/apply"
	c "github.com/wellboard/wellboard/internal/contracts"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
	"os"
	"sort"
	"testing"
	"time"
)

type mock struct{}

func (mock) Allowed(context.Context, string, string) bool { return true }
func (mock) Validate(context.Context, apply.Plan) error   { return nil }
func (mock) Install(context.Context, apply.Plan) error    { return nil }
func (mock) Health(context.Context, apply.Plan) error     { return nil }
func (mock) SafeMode(context.Context) error               { return nil }
func TestLifecycle(t *testing.T) {
	v := store.Vault{Root: t.TempDir()}
	b, e := os.ReadFile("../../contracts/fixtures/acceptance-profile.json")
	if e != nil {
		t.Fatal(e)
	}
	if e = apply.NewSafe(v, mock{}).Bootstrap(apply.Change{Plan: apply.Plan{Profile: b}}, 1); e != nil {
		t.Fatal(e)
	}
	m, e := manager(mock{}, v, mock{}, func(context.Context, model.Profile) (apply.Change, error) { return apply.Change{}, nil }, nil)
	if e != nil {
		t.Fatal(e)
	}
	call := func(name string, r c.Request) any {
		for i := 0; i < 1000; i++ {
			raw, _ := json.Marshal(r)
			rep := m.Call(context.Background(), "0123456789abcdef0123456789abcdef", name, raw)
			if rep.Error != nil {
				t.Fatal(name, rep.Error)
			}
			task, ok := rep.Data.(c.Task)
			if !ok {
				return rep.Data
			}
			if task.Error != nil {
				t.Fatal(task.Error)
			}
			if task.State == "done" {
				return task.Result
			}
			name = "tasks.get"
			r = c.Request{ID: task.ID}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("timeout")
		return nil
	}
	p := call("config.get", c.Request{}).(model.Profile)
	d := call("config.save", c.Request{Profile: &p, Revision: 1}).(c.Draft)
	tx := call("config.apply", c.Request{Revision: d.Revision}).(c.Transaction)
	if tx.Deadline == "" || call("config.transaction", c.Request{}).(c.Transaction) != tx || call("config.confirm", c.Request{ID: tx.ID}).(c.Transaction).State != "COMMITTED" {
		t.Fatal(tx)
	}
	tx = call("config.rollback", c.Request{Revision: 2}).(c.Transaction)
	if call("config.abort", c.Request{ID: tx.ID}).(c.Transaction).State != "ROLLED_BACK" {
		t.Fatal(tx)
	}
	samples := make([]time.Duration, 200)
	for i := range samples {
		start := time.Now()
		if call("status", c.Request{}).(c.Status).Revision != 2 {
			t.Fatal("revision")
		}
		samples[i] = time.Since(start)
	}
	sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
	t.Log("status p95", samples[189])
	if samples[189] > 250*time.Millisecond {
		t.Fatal("slow")
	}
}
