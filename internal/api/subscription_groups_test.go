package api

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	c "github.com/wellboard/wellboard/internal/contracts"
	"github.com/wellboard/wellboard/internal/model"
)

func TestSubscriptionGroupRefresh(t *testing.T) {
	for _, mode := range []string{"manual", "scheduled", "rollback"} {
		t.Run(mode, func(t *testing.T) {
			m, rt, v := scheduledFixture(t)
			ctx := context.Background()
			p, err := m.store.Active(ctx)
			if err != nil {
				t.Fatal(err)
			}
			p.Servers = []model.ProfileServer{
				{ID: "first", Name: "First", SubscriptionID: "a", Type: "vless", Missing: true},
				{ID: "second", Name: "Second", SubscriptionID: "a", Type: "vless", Missing: true, Disabled: true},
				{ID: "third", Name: "Third", SubscriptionID: "b", Type: "vless", Missing: true},
			}
			p.ServerGroups = []model.ServerGroup{
				{ID: "ordered", Name: "Ordered", SubscriptionID: "a", Strategy: "fallback", ServerIDs: []string{"second", "first"}},
				{ID: "manual", Name: "Manual", Strategy: "ordered", ServerIDs: []string{"first"}},
				{ID: "choice", Name: "Choice", SubscriptionID: "a", Strategy: "select", SelectedID: "first", ServerIDs: []string{"first", "second"}},
				{ID: "other", Name: "Other", SubscriptionID: "b", Strategy: "ordered", ServerIDs: []string{"third"}},
			}
			if err := p.Validate(); err != nil {
				t.Fatal(err)
			}
			if _, err := m.store.(scheduledStore).CommitScheduled(ctx, p.Revision, p); err != nil {
				t.Fatal(err)
			}
			old, err := m.store.Active(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var got model.Profile
			if mode == "manual" {
				m.access = grants{refreshMethod: true, "config.save": true, "config.cancel": true}
				if reply := m.refreshSubscription(ctx, testSID, "a"); reply.Error != nil || m.draft == nil {
					t.Fatal("manual", reply.Error)
				}
				got = *m.draft
				active, e := m.store.Active(ctx)
				if e != nil || len(active.Servers) != 3 || !sameServerGroups(active.ServerGroups, old.ServerGroups) {
					t.Fatal("active membership changed before commit")
				}
				raw, _ := json.Marshal(c.Request{Revision: got.Revision})
				if reply := m.Call(ctx, testSID, "config.cancel", raw); reply.Error != nil || m.draft != nil {
					t.Fatal("cancel", reply.Error)
				}
			} else {
				q := subscriptionQueue{}
				now := time.Now()
				if mode == "rollback" {
					rt.fail = true
					if status := m.runDueSubscription(ctx, q, now); status != "apply_failed" {
						t.Fatal("rollback", status)
					}
					restored, e := m.store.Active(ctx)
					if e != nil || len(restored.Servers) != 3 || !sameServerGroups(restored.ServerGroups, old.ServerGroups) {
						t.Fatal("partial group update")
					}
					now = now.Add(time.Minute)
				}
				if status := m.runDueSubscription(ctx, q, now); status != "updated" {
					t.Fatal(status)
				}
				got, err = m.store.Active(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if status := m.runDueSubscription(ctx, q, now.Add(time.Minute)); status != "unchanged" {
					t.Fatal("duplicate", status)
				}
			}
			if len(got.Servers) != 4 || got.Servers[3].SubscriptionID != "a" || got.Servers[3].Missing {
				t.Fatal("server count")
			}
			id := got.Servers[3].ID
			if !slices.Equal(got.ServerGroups[0].ServerIDs, []string{"second", "first", id}) || !slices.Equal(got.ServerGroups[2].ServerIDs, []string{"first", "second", id}) || got.ServerGroups[2].SelectedID != "first" {
				t.Fatal("priority or selection changed")
			}
			for _, i := range []int{1, 3} {
				if !slices.Equal(got.ServerGroups[i].ServerIDs, old.ServerGroups[i].ServerIDs) {
					t.Fatal("unrelated group changed")
				}
			}
			j, e := v.Read()
			if e != nil || j.Pending || v.Check(j.History) != nil {
				t.Fatal("journal", e)
			}
		})
	}
}

func TestBoundGroupInventoryEdit(t *testing.T) {
	for _, method := range []string{"config.save", "backup.import"} {
		t.Run(method, func(t *testing.T) {
			m, _, _ := scheduledFixture(t)
			ctx := context.Background()
			p, err := m.store.Active(ctx)
			if err != nil {
				t.Fatal(err)
			}
			p.Servers = []model.ProfileServer{{ID: "first", Name: "First", SubscriptionID: "a", Type: "vless", Missing: true}, {ID: "second", Name: "Second", SubscriptionID: "a", Type: "vless", Missing: true}}
			p.ServerGroups = []model.ServerGroup{{ID: "group", Name: "Auto", Strategy: "ordered", SubscriptionID: "a", ServerIDs: []string{"first", "second"}}}
			if _, err := m.store.(scheduledStore).CommitScheduled(ctx, p.Revision, p); err != nil {
				t.Fatal(err)
			}
			m.access = grants{method: true, "config.save": true, "tasks.get": true}
			submit := func(change func(*model.Profile)) c.Reply {
				current, err := m.store.Active(ctx)
				if err != nil {
					t.Fatal(err)
				}
				change(&current)
				if current.Validate() != nil {
					t.Fatal("invalid fixture")
				}
				return submitGroupEdit(t, m, method, current)
			}
			for _, edit := range []func(*model.Profile){
				func(p *model.Profile) { p.Servers = p.Servers[:1]; p.ServerGroups[0].ServerIDs = []string{"first"} },
				func(p *model.Profile) {
					p.Servers[1].SubscriptionID = "b"
					p.ServerGroups[0].ServerIDs = []string{"first"}
				},
				func(p *model.Profile) { p.Servers[1].Missing = false },
			} {
				r := submit(edit)
				if r.Error == nil || r.Error.Code != "forbidden" || m.draft != nil {
					t.Fatalf("inventory mutation not refused: %+v", r.Error)
				}
			}
			r := submit(func(p *model.Profile) {
				p.ServerGroups[0].ServerIDs = []string{"second", "first"}
				p.Servers[0].Disabled = true
			})
			if r.Error != nil || m.draft == nil {
				t.Fatal("ordinary edit refused", r.Error)
			}
		})
	}
}

func TestSubscriptionGroupGrowthLimit(t *testing.T) {
	groups := make([]model.ServerGroup, 1024)
	for i := range groups {
		groups[i] = model.ServerGroup{SubscriptionID: "a", ServerIDs: []string{"prior"}}
	}
	p := model.Profile{ServerGroups: groups}
	added := make([]model.ProfileServer, 16)
	for i := range added {
		added[i].ID = model.NewID()
	}
	if extendSubscriptionGroups(&p, "a", added) || &p.ServerGroups[0] != &groups[0] || len(groups[0].ServerIDs) != 1 {
		t.Fatal("expanded oversized group set")
	}
	if !extendSubscriptionGroups(&p, "b", added) || &p.ServerGroups[0] != &groups[0] {
		t.Fatal("touched unrelated groups")
	}
}

func TestTagGroupEdit(t *testing.T) {
	for _, method := range []string{"config.save", "backup.import"} {
		t.Run(method, func(t *testing.T) {
			ctx := context.Background()
			m, _, _ := scheduledFixture(t)
			p, err := m.store.Active(ctx)
			if err != nil {
				t.Fatal(err)
			}
			p.Servers = []model.ProfileServer{{ID: "first", Name: "First", SubscriptionID: "a", Type: "vless", Tags: []string{"Видеосвязь"}}, {ID: "second", Name: "Second", SubscriptionID: "b", Type: "vless"}}
			p.ServerGroups = []model.ServerGroup{{ID: "group", Name: "Auto", Strategy: "select", SelectedID: "first", Tag: "Видеосвязь", ServerIDs: []string{"first"}}}
			if err := p.Validate(); err != nil {
				t.Fatal(err)
			}
			if _, err := m.store.(scheduledStore).CommitScheduled(ctx, p.Revision, p); err != nil {
				t.Fatal(err)
			}
			current, err := m.store.Active(ctx)
			if err != nil {
				t.Fatal(err)
			}
			m.access = grants{method: true, "config.save": true, "tasks.get": true}
			submit := func() c.Reply { return submitGroupEdit(t, m, method, current) }
			current.Servers[1].Tags = []string{"Видеосвязь"}
			if reply := submit(); reply.Error == nil || reply.Error.Code != "invalid" || m.draft != nil {
				t.Fatal("accepted stale membership")
			}
			current.Servers[0].Tags = nil
			current.ServerGroups[0].ServerIDs = []string{"second"}
			if reply := submit(); reply.Error == nil || reply.Error.Code != "invalid" || m.draft != nil {
				t.Fatal("selected server lost its tag")
			}
			current.Servers[0].Tags = []string{"Видеосвязь"}
			current.ServerGroups[0].ServerIDs = []string{"second", "first"}
			if reply := submit(); reply.Error != nil || m.draft == nil || !sameProfileServers(m.draft.Servers, current.Servers) || !sameServerGroups(m.draft.ServerGroups, current.ServerGroups) {
				t.Fatal("consistent tag edit rejected", reply.Error)
			}
			live, e := m.store.Active(ctx)
			if e != nil || sameProfileServers(live.Servers, current.Servers) || sameServerGroups(live.ServerGroups, current.ServerGroups) {
				t.Fatal("draft changed live profile")
			}
		})
	}
}

func submitGroupEdit(t *testing.T, m *Manager, method string, current model.Profile) c.Reply {
	t.Helper()
	ctx := context.Background()
	req := c.Request{Profile: &current, Revision: current.Revision}
	b, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	reply := m.Call(ctx, testSID, method, b)
	if method != "backup.import" || reply.Error != nil {
		return reply
	}
	task := reply.Data.(c.Task)
	arg, _ := json.Marshal(c.Request{ID: task.ID})
	for n := 0; n < 200 && task.State == "running"; n++ {
		time.Sleep(time.Millisecond)
		poll := m.Call(ctx, testSID, "tasks.get", arg)
		if poll.Error != nil {
			t.Fatal(poll.Error)
		}
		task = poll.Data.(c.Task)
	}
	if task.State == "running" {
		t.Fatal("import stalled")
	}
	return c.Reply{Error: task.Error, Data: task.Result}
}

func TestSameServerGroupsHealthCheck(t *testing.T) {
	original := []model.ServerGroup{{ID: "pool", Strategy: "fallback", ServerIDs: []string{"a", "b"}, HealthCheck: model.HealthCheckHTTPS204}}
	updated := slices.Clone(original)
	if !sameServerGroups(original, updated) {
		t.Fatal("identical checked groups differ")
	}
	updated[0].HealthCheck = ""
	if sameServerGroups(original, updated) {
		t.Fatal("lost health_check was not detected")
	}
}
