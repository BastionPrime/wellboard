package api

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wellboard/wellboard/internal/apply"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
	"github.com/wellboard/wellboard/internal/subscription"
)

type autoRuntime struct {
	fail        bool
	calls       int
	duringFetch func()
	fetchError  error
	userinfo    string
}

func (a *autoRuntime) Validate(context.Context, apply.Plan) error { return nil }
func (a *autoRuntime) Install(context.Context, apply.Plan) error  { return nil }
func (a *autoRuntime) SafeMode(context.Context) error             { return nil }
func (a *autoRuntime) Health(context.Context, apply.Plan) error {
	if a.fail {
		a.fail = false
		return errors.New("test health failure")
	}
	return nil
}
func (a *autoRuntime) Fetch(ctx context.Context, address, hwid string, d subscription.DeviceInfo) ([]byte, subscription.ResponseHeaders, error) {
	a.calls++
	if a.duringFetch != nil {
		a.duringFetch()
	}
	if a.fetchError != nil {
		return nil, subscription.ResponseHeaders{}, a.fetchError
	}
	return []byte("proxies:\n - {name: Test, type: hysteria2, server: host.invalid, port: 443, password: fixture}\n"), subscription.ResponseHeaders{Userinfo: a.userinfo}, nil
}
func scheduledFixture(t *testing.T) (*Manager, *autoRuntime, store.Vault) {
	t.Helper()
	v := store.Vault{Root: filepath.Join(t.TempDir(), "profiles")}
	d, e := v.BeginURLs("profile")
	if e != nil {
		t.Fatal(e)
	}
	a, e := d.Put("https://example.invalid/a")
	if e != nil {
		t.Fatal(e)
	}
	b, e := d.Put("https://example.invalid/b")
	if e != nil {
		t.Fatal(e)
	}
	if d.Commit() != nil {
		t.Fatal("URLs")
	}
	p := model.Profile{ID: "profile", Revision: 1, SchemaVersion: 1, DefaultAction: model.RouteAction{Kind: "DIRECT"}, Subscriptions: []model.Subscription{{ID: "a", Name: "A", URLRef: a, Enabled: true, AutoMinutes: 1}, {ID: "b", Name: "B", URLRef: b, Enabled: true}}}
	raw, _ := json.Marshal(p)
	runtime := new(autoRuntime)
	sm := apply.NewSafe(v, runtime, 0)
	if e := sm.Bootstrap(apply.Change{Plan: apply.Plan{Profile: raw}}, 1); e != nil {
		t.Fatal(e)
	}
	if e := sm.Recover(); e != nil {
		t.Fatal(e)
	}
	adapter := apply.Adapter[model.Profile, model.ApplyTransaction]{Manager: sm, Resolve: func(context.Context, model.Profile) (apply.Change, error) { return apply.Change{}, nil }}
	m := NewManager(grants{"config.save": true}, adapter)
	m.EnableSubscriptions(v, &subscription.Updater{Fetcher: runtime, HWID: "TESTDEVICEFIXTURE", Device: &subscription.DeviceInfo{OS: "OpenWrt"}})
	return m, runtime, v
}
func TestScheduledLifecycle(t *testing.T) {
	m, rt, v := scheduledFixture(t)
	ctx := context.Background()
	now := time.Now()
	q := subscriptionQueue{}
	if got := m.runDueSubscription(ctx, q, now); got != "updated" {
		t.Fatal(got)
	}
	j, err := v.Read()
	if err != nil || j.Pending || j.Result != "COMMITTED" || len(j.History) != 2 || j.History[0].Revision != 2 || j.History[0].Initiator != "scheduler" || m.draft != nil {
		t.Fatal("auto commit")
	}
	if got := m.runDueSubscription(ctx, q, now.Add(59*time.Second)); got != "idle" || rt.calls != 1 {
		t.Fatal(got, rt.calls)
	}
	if got := m.runDueSubscription(ctx, q, now.Add(time.Minute)); got != "unchanged" || rt.calls != 2 || m.base != 2 {
		t.Fatal(got, rt.calls)
	}
	p, _ := m.store.Active(ctx)
	if len(p.Servers) != 1 || p.Servers[0].SubscriptionID != "a" {
		t.Fatal("manual source fetched")
	}
	p.Subscriptions[0].AutoMinutes = 10081
	if p.Validate() == nil {
		t.Fatal("oversized interval")
	}
}
func TestScheduledRollback(t *testing.T) {
	m, rt, v := scheduledFixture(t)
	rt.fail = true
	ctx := context.Background()
	now := time.Now()
	q := subscriptionQueue{}
	if got := m.runDueSubscription(ctx, q, now); got != "apply_failed" {
		t.Fatal(got)
	}
	j, err := v.Read()
	if err != nil || j.Pending || j.Result != "ROLLED_BACK" || j.History[0].Revision != 3 || m.base != 3 || m.draft != nil {
		t.Fatal("rollback")
	}
	if entries, err := os.ReadDir(filepath.Join(filepath.Dir(v.Root), "sources", "proxies")); err != nil || len(entries) != 0 {
		t.Fatal("orphan after rollback")
	}
	if got := m.runDueSubscription(ctx, q, now.Add(time.Minute)); got != "updated" || m.base != 4 {
		t.Fatal(got, m.base)
	}
}
func TestScheduledEditDuringFetch(t *testing.T) {
	m, rt, v := scheduledFixture(t)
	ctx := context.Background()
	now := time.Now()
	q := subscriptionQueue{}
	rt.duringFetch = func() {
		p, e := m.store.Active(ctx)
		if e != nil {
			t.Fatal(e)
		}
		p.Subscriptions[1].Name = "Manual edit"
		m.access = grants{"config.save": true, refreshMethod: true}
		raw, _ := json.Marshal(map[string]any{"profile": p, "revision": 1})
		if x := m.Call(ctx, testSID, "config.save", raw); x.Error != nil {
			t.Fatal(x.Error.Code)
		}
	}
	if got := m.runDueSubscription(ctx, q, now); got != "deferred" || m.draft == nil || m.draft.Subscriptions[1].Name != "Manual edit" || len(m.draft.Servers) != 0 {
		t.Fatal(got)
	}
	p, err := m.store.Active(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rows := m.SubscriptionChecks(p)
	if len(rows) != 1 || rows[0].Result != "deferred" || rows[0].Success != 0 || rows[0].Next != now.Add(time.Minute).Unix() {
		t.Fatal("wrong deferred status")
	}
	if got := m.runDueSubscription(ctx, q, now.Add(time.Minute)); got != "deferred" || rt.calls != 1 {
		t.Fatal(got)
	}
	j, e := v.Read()
	if e != nil || j.Pending || j.History[0].Revision != 1 {
		t.Fatal("published over draft")
	}
}

func TestScheduleStatus(t *testing.T) {
	m, rt, _ := scheduledFixture(t)
	ctx := context.Background()
	now := time.Now().Truncate(time.Second)
	q := subscriptionQueue{}
	p, err := m.store.Active(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rt.duringFetch = func() {
		checks := m.SubscriptionChecks(p)
		if len(checks) != 1 || checks[0].Result != "running" {
			t.Fatal("missing running status")
		}
	}
	if result := m.runDueSubscription(ctx, q, now); result != "updated" {
		t.Fatal(result)
	}
	checks := m.SubscriptionChecks(p)
	if len(checks) != 1 || checks[0].Success != now.Unix() || checks[0].Next != now.Unix()+60 {
		t.Fatal("incorrect success")
	}
	for i, tc := range []struct {
		err  error
		code string
	}{
		{subscription.ErrHWIDLimit, "device_limit"}, {subscription.ErrHWIDNotSupported, "hwid_rejected"}, {subscription.ErrExpired, "expired"}, {subscription.ErrRemoved, "revoked"}, {subscription.ErrRevoked, "revoked"}, {subscription.ErrEmptySubscription, "empty"}, {subscription.ErrNotFound, "not_found"}, {subscription.ErrForbidden, "forbidden"}, {subscription.ErrBodyTooLarge, "too_large"}, {subscription.ErrIntegrity, "invalid"}, {subscription.ErrUnknownFormat, "invalid"}, {errors.New("https://example.invalid/private"), "fetch_failed"},
	} {
		rt.fetchError = tc.err
		at := now.Add(time.Duration(i+1) * time.Minute)
		if result := m.runDueSubscription(ctx, q, at); result != tc.code {
			t.Fatal(i, result)
		}
		rows := m.SubscriptionChecks(p)
		if len(rows) != 1 || rows[0].ID != "a" || rows[0].Attempt != at.Unix() || rows[0].Next != at.Unix()+60 || rows[0].Success != now.Unix() || rows[0].Result != tc.code {
			t.Fatal("last success or error lost", i)
		}
		raw, _ := json.Marshal(rows)
		if strings.Contains(string(raw), "example.invalid") || strings.Contains(string(raw), p.Subscriptions[0].URLRef) {
			t.Fatal("private data in status")
		}
	}
	if checks[0].Result != "updated" {
		t.Fatal("published snapshot mutated")
	}
	for _, mutate := range []func(*model.Subscription){func(s *model.Subscription) { s.Enabled = false }, func(s *model.Subscription) { s.AutoMinutes++ }, func(s *model.Subscription) { s.URLRef = "new" }} {
		saved := p.Subscriptions[0]
		mutate(&p.Subscriptions[0])
		if len(m.SubscriptionChecks(p)) != 0 {
			t.Fatal("wrong source status")
		}
		p.Subscriptions[0] = saved
	}
	m.checks.retain(nil)
	if len(m.SubscriptionChecks(p)) != 0 {
		t.Fatal("obsolete record retained")
	}
}

func TestWithdrawActive(t *testing.T) {
	for _, tc := range []struct {
		err    error
		result string
	}{{subscription.ErrRemoved, "revoked"}, {subscription.ErrExpired, "expired"}, {subscription.ErrRevoked, "revoked"}} {
		t.Run(tc.result, func(t *testing.T) {
			m, rt, v := scheduledFixture(t)
			ctx := context.Background()
			now := time.Now()
			q := subscriptionQueue{}
			run := func(err error, expected string, rev uint64) model.Profile {
				t.Helper()
				rt.fetchError = err
				got := m.runDueSubscription(ctx, q, now)
				now = now.Add(time.Minute)
				p, e := m.store.Active(ctx)
				if e != nil || got != expected || p.Revision != rev || len(p.Servers) != 1 || m.draft != nil {
					t.Fatalf("result %s, revision %d, rows %d", got, p.Revision, len(p.Servers))
				}
				return p
			}
			full := run(nil, "updated", 2)
			for _, e := range []error{subscription.ErrSourceUnavailable, subscription.ErrEmptySubscription, subscription.ErrUnknownFormat, subscription.ErrHWIDLimit, subscription.ErrNotFound, subscription.ErrForbidden} {
				p := run(e, scheduleError(e), 2)
				if !sameProfileServers(p.Servers, full.Servers) {
					t.Fatal("temporary error changed live server")
				}
			}
			gone := run(tc.err, tc.result, 3)
			if !gone.Servers[0].Missing || gone.Servers[0].SecretRef != "" || gone.Servers[0].Disabled || gone.Servers[0].ID != full.Servers[0].ID {
				t.Fatal("withdrawn server remains available or lost identity")
			}
			run(tc.err, tc.result, 3)
			run(subscription.ErrSourceUnavailable, "fetch_failed", 3)
			back := run(nil, "updated", 4)
			if back.Servers[0].Missing || back.Servers[0].SecretRef == "" || back.Servers[0].ID != full.Servers[0].ID {
				t.Fatal("did not restore server")
			}
			j, e := v.Read()
			if e != nil || j.Pending || len(j.History) != 4 || j.Result != "COMMITTED" {
				t.Fatal("unexpected journal")
			}
		})
	}
}

func TestUsageMetadata(t *testing.T) {
	m, rt, _ := scheduledFixture(t)
	ctx := context.Background()
	now := time.Now()
	q := subscriptionQueue{}
	rt.userinfo = "upload=0; download=9007199254740993; total=9223372036854775807; expire=1893456000; token=do-not-return"
	if result := m.runDueSubscription(ctx, q, now); result != "updated" {
		t.Fatal(result)
	}
	p, e := m.store.Active(ctx)
	if e != nil {
		t.Fatal(e)
	}
	rows := m.SubscriptionUsage(p)
	if len(rows) != 1 || rows[0].ID != "a" || rows[0].Observed <= 0 || rows[0].Upload != "0" || rows[0].Download != "9007199254740993" || rows[0].Total != "9223372036854775807" || rows[0].Expire != 1893456000 {
		t.Fatal("wrong counters")
	}
	raw, _ := json.Marshal(rows)
	if strings.Contains(string(raw), "do-not-return") || strings.Contains(string(raw), p.Subscriptions[0].URLRef) {
		t.Fatal("private data in usage")
	}
	rt.fetchError = subscription.ErrSourceUnavailable
	if result := m.runDueSubscription(ctx, q, now.Add(time.Minute)); result != "fetch_failed" || m.SubscriptionUsage(p)[0] != rows[0] {
		t.Fatal("lost last reading")
	}
	rt.fetchError = nil
	rt.userinfo = "Upload=12; download=-1; total=9223372036854775808"
	if result := m.runDueSubscription(ctx, q, now.Add(2*time.Minute)); result != "unchanged" || m.base != 2 {
		t.Fatal("metadata caused publication")
	}
	after := m.SubscriptionUsage(p)
	if len(after) != 1 || after[0].Upload != "12" || after[0].Download != "" || after[0].Total != "" || after[0].Expire != 0 {
		t.Fatal("invalid counter handling")
	}
	p.Subscriptions[0].URLRef = "other"
	if len(m.SubscriptionUsage(p)) != 0 {
		t.Fatal("wrong source visible")
	}
	rt.userinfo = "garbage; upload=bad"
	if result := m.runDueSubscription(ctx, q, now.Add(3*time.Minute)); result != "unchanged" {
		t.Fatal(result)
	}
	p, e = m.store.Active(ctx)
	if e != nil || len(m.SubscriptionUsage(p)) != 0 {
		t.Fatal("obsolete values visible")
	}
}

func TestLocalExpiry(t *testing.T) {
	m, rt, v := scheduledFixture(t)
	ctx := context.Background()
	now := time.Now()
	q := subscriptionQueue{}
	rt.userinfo = "expire=2000000000"
	if got := m.runDueSubscription(ctx, q, now); got != "updated" {
		t.Fatal(got)
	}
	active, _ := m.store.Active(ctx)
	if active.Subscriptions[0].ExpiresAt != 2000000000 {
		t.Fatal("deadline not published")
	}
	rt.userinfo = "expire=2000000300"
	if got := m.runDueSubscription(ctx, q, now.Add(time.Minute)); got != "updated" {
		t.Fatal("renewal ignored", got)
	}
	renewed, _ := m.store.Active(ctx)
	if renewed.Revision != 3 || renewed.Subscriptions[0].ExpiresAt != 2000000300 || renewed.Servers[0].SecretRef != active.Servers[0].SecretRef {
		t.Fatal("unexpected renewal")
	}
	rt.userinfo = "expire=bad; upload=1"
	if got := m.runDueSubscription(ctx, q, now.Add(2*time.Minute)); got != "unchanged" {
		t.Fatal("malformed header cleared deadline", got)
	}
	if got := m.ExpireSubscriptions(ctx, time.Unix(2000000000, 0)); got != "idle" {
		t.Fatal("expired before renewed deadline", got)
	}
	m.draft = &renewed
	if got := m.ExpireSubscriptions(ctx, time.Unix(2000000300, 0)); got != "deferred" || m.draft != &renewed {
		t.Fatal("draft overwritten")
	}
	m.draft = nil
	if got := m.ExpireSubscriptions(ctx, time.Unix(2000000300, 0)); got != "expired" {
		t.Fatal(got)
	}
	expired, _ := m.store.Active(ctx)
	if expired.Revision != 4 || expired.Subscriptions[0].Unavailable != "expired" || expired.Subscriptions[1].Unavailable != "" || !expired.Servers[0].Missing || expired.Servers[0].SecretRef != "" || rt.calls != 3 {
		t.Fatal("invalid expiry transition")
	}
	if got := m.ExpireSubscriptions(ctx, time.Unix(2000000400, 0)); got != "idle" {
		t.Fatal("repeated expiry")
	}
	j, e := v.Read()
	if e != nil || j.Pending || j.History[0].Revision != 4 || j.History[1].Revision != 3 {
		t.Fatal("wrong history")
	}
	rt.userinfo = "expire=0"
	if got := m.runDueSubscription(ctx, q, time.Unix(2000000400, 0)); got != "updated" {
		t.Fatal("explicit reset", got)
	}
	fresh, _ := m.store.Active(ctx)
	if fresh.Subscriptions[0].ExpiresAt != 0 || fresh.Subscriptions[0].Unavailable != "" || fresh.Servers[0].Missing {
		t.Fatal("renewal did not restore access")
	}
}

func TestExpiryManualOnlyAndRollback(t *testing.T) {
	m, rt, _ := scheduledFixture(t)
	ctx := context.Background()
	p, _ := m.store.Active(ctx)
	p.Subscriptions[1].ExpiresAt = 2000000000
	p.Servers = []model.ProfileServer{{ID: "edge", Name: "Edge", Type: "vless", SubscriptionID: "b", SecretRef: "prior", Disabled: true}}
	if _, err := m.store.(scheduledStore).CommitScheduled(ctx, p.Revision, p); err != nil {
		t.Fatal(err)
	}
	rt.fail = true
	if got := m.ExpireSubscriptions(ctx, time.Unix(2000000000, 0)); got != "apply_failed" {
		t.Fatal(got)
	}
	prior, _ := m.store.Active(ctx)
	if prior.Revision != 4 || prior.Servers[0].Missing || prior.Subscriptions[1].Unavailable != "" {
		t.Fatal("failed expiry not rolled back")
	}
	if got := m.ExpireSubscriptions(ctx, time.Unix(2000000001, 0)); got != "expired" {
		t.Fatal(got)
	}
	current, _ := m.store.Active(ctx)
	if !current.Servers[0].Disabled || !current.Servers[0].Missing || current.Revision != 5 || rt.calls != 0 {
		t.Fatal("manual-only source was fetched or state lost")
	}
}
