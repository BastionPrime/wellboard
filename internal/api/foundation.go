package api

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"github.com/wellboard/wellboard/internal/auth"
	c "github.com/wellboard/wellboard/internal/contracts"
	"github.com/wellboard/wellboard/internal/model"
	"net/netip"
	"reflect"
	"slices"

	"sync"
	"time"
)

var catalog = c.Methods()

type job struct {
	owner   [32]byte
	method  string
	task    c.Task
	expires time.Time
}

func NewBlockedManager(access c.Access, reason string) *Manager {
	return &Manager{access: access, blocked: reason}
}

type Manager struct {
	checks         scheduleChecks
	urls           *subscriptionURLs
	refresh        *subscriptionRefresh
	nikki          *nikkiImport
	blocked        string
	access         c.Access
	store          c.Store
	modules        map[string]c.Module
	mu             sync.Mutex
	jobs           map[string]job
	slots          chan struct{}
	edit           sync.Mutex
	draft          *model.Profile
	base, sequence uint64
}

func NewManager(a c.Access, s c.Store) *Manager {
	return &Manager{access: a, store: s, modules: map[string]c.Module{}, jobs: map[string]job{}, slots: make(chan struct{}, 4)}
}

var moduleTypes = map[string]any{
	"config.validate": c.Valid{},
	"config.confirm":  c.Transaction{}, "config.abort": c.Transaction{}, "config.transaction": c.Transaction{},
	"status": c.Status{}, "diagnostics.run": c.Diagnostics{}, "servers.check": c.Check{}, "subscriptions.refresh": c.Revision{}, "connections.list": c.Connections{}, "connections.close": c.Closed{}, "routes.explain": c.Route{}, "backup.export_secrets": c.EncryptedBackup{}}

// Register during startup, before serving calls.
func (m *Manager) Register(method string, module c.Module) error {
	if _, ok := moduleTypes[method]; !ok || module == nil || m.modules[method] != nil {
		return errors.New("invalid module registration")
	}
	m.modules[method] = module
	return nil
}
func fault(code string) c.Reply { return c.Reply{Error: &c.Fault{Code: code}} }
func answer(data any, err error) c.Reply {
	switch {
	case errors.Is(err, c.ErrUnsupportedProtocol):
		return c.Reply{Error: &c.Fault{Code: "invalid_profile", Message: c.ErrUnsupportedProtocol.Error()}}
	case errors.Is(err, model.ErrProfile):
		return fault("invalid")
	case errors.Is(err, c.ErrConflict):
		return fault("conflict")
	case errors.Is(err, context.DeadlineExceeded):
		return fault("timeout")
	case err != nil || data == nil:
		return fault("unavailable")
	}
	b, e := json.Marshal(data)
	if e != nil || len(b) > 1<<20 {
		return fault("too_large")
	}
	return c.Reply{Data: data}
}
func decodeCall(method string, s c.Method, raw []byte) (c.Request, bool) {
	var r c.Request
	var fields map[string]json.RawMessage
	if !model.StrictJSON(raw, &r) || json.Unmarshal(raw, &fields) != nil || fields == nil {
		return r, false
	}
	for k := range fields {
		if !slices.Contains(s.Fields, k) {
			return r, false
		}
	}
	for _, k := range s.Fields {
		if fields[k] == nil && method != "connections.list" && !(method == "routes.explain" && k != "destination") {
			return r, false
		}
	}
	for k, v := range map[string]string{"id": r.ID, "device_id": r.DeviceID, "server_id": r.ServerID, "rule_id": r.RuleID} {
		if fields[k] != nil && !model.ValidID(v) {
			return r, false
		}
	}
	if fields["revision"] != nil && (r.Revision == 0 || r.Revision >= 1<<53) {
		return r, false
	}
	if fields["since"] != nil && !model.ValidID(r.Since) || fields["port"] != nil && r.Port == 0 || fields["family"] != nil && r.Family != 4 && r.Family != 6 || fields["protocol"] != nil && r.Protocol == "" {
		return r, false
	}
	if method == "routes.explain" {
		ip, err := netip.ParseAddr(r.Destination)
		if err == nil {
			if ip.Zone() != "" || ip.Is4In6() || (r.Family == 4 && !ip.Is4()) || (r.Family == 6 && !ip.Is6()) {
				return r, false
			}
		} else if !model.ValidDomain(r.Destination) {
			return r, false
		}
	}
	if r.IP != "" {
		if ip, e := netip.ParseAddr(r.IP); e != nil || ip.Zone() != "" {
			return r, false
		}
	}
	if r.Domain != "" && !model.ValidDomain(r.Domain) || r.Protocol != "" && r.Protocol != "tcp" && r.Protocol != "udp" || r.Limit < 0 || r.Limit > 200 || r.Offset < 0 || r.Offset > 100000 {
		return r, false
	}
	if method == "connections.list" && r.Limit == 0 {
		r.Limit = 50
	}
	return r, r.Profile == nil || r.Profile.Validate() == nil
}
func (m *Manager) Call(ctx context.Context, sid, method string, raw []byte) c.Reply {
	spec, ok := catalog[method]
	if !ok {
		return fault("unknown_method")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if !auth.ValidSID(sid) || m.access == nil || !m.access.Allowed(ctx, sid, method) {
		return fault("forbidden")
	}
	if method == "connections.close" && !m.access.Allowed(ctx, sid, "connections.list") {
		return fault("forbidden")
	}
	if method == "diagnostics.run" && !m.access.Allowed(ctx, sid, "tasks.get") {
		return fault("forbidden")
	}
	if len(raw) > spec.Max {
		return fault("too_large")
	}
	r, ok := decodeCall(method, spec, raw)
	if !ok {
		return fault("invalid")
	}
	if m.blocked != "" {
		return c.Reply{Error: &c.Fault{Code: "unavailable", Message: m.blocked}}
	}
	owner := sha256.Sum256([]byte(sid))
	if method == "tasks.get" {
		m.mu.Lock()
		j, ok := m.jobs[r.ID]
		m.mu.Unlock()
		if !ok || owner != j.owner || time.Now().After(j.expires) || !m.access.Allowed(ctx, sid, j.method) {
			return fault("forbidden")
		}
		return answer(j.task, nil)
	}
	if !spec.Async {
		return m.execute(ctx, sid, method, r)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, j := range m.jobs {
		if time.Now().After(j.expires) {
			delete(m.jobs, id)
		}
	}
	if len(m.jobs) >= 16 {
		return fault("busy")
	}
	select {
	case m.slots <- struct{}{}:
	default:
		return fault("busy")
	}
	task := c.Task{Method: method, ID: model.NewID(), State: "running"}
	j := job{owner, method, task, time.Now().Add(5 * time.Minute)}
	m.jobs[task.ID] = j
	go func(j job) {
		defer func() { <-m.slots }()
		ctx, cancel := context.WithTimeout(context.Background(), time.Duration(spec.Seconds)*time.Second)
		defer cancel()
		result := fault("forbidden")
		if m.access.Allowed(ctx, sid, method) {
			result = m.execute(ctx, sid, method, r)
		}
		j.task.State = "done"
		j.task.Result = result.Data
		if result.Error != nil {
			j.task.State = "failed"
			j.task.Error = result.Error
		}
		m.mu.Lock()
		m.jobs[j.task.ID] = j
		m.mu.Unlock()
	}(j)
	return answer(task, nil)
}
func (m *Manager) execute(ctx context.Context, sid, name string, r c.Request) c.Reply {
	if name == ruleRefreshMethod {
		return m.manualRuleSet(ctx, sid, r)
	}
	if name == refreshMethod && m.refresh != nil {
		return m.refreshSubscription(ctx, sid, r.ID)
	}
	if name == previewMethod || name == importMethod {
		if m.nikki == nil {
			return fault("unavailable")
		}
		if name == previewMethod {
			return m.nikki.preview(ctx, sid)
		}
		if !m.access.Allowed(ctx, sid, previewMethod) || !m.access.Allowed(ctx, sid, "config.save") {
			return fault("forbidden")
		}
	}
	if name == "config.validate" && r.Profile == nil {
		return fault("invalid")
	}
	if mod := m.modules[name]; mod != nil {
		data, err := mod.Run(ctx, name, r)
		if ctx.Err() != nil {
			return fault("timeout")
		}
		if err != nil {
			return answer(nil, err)
		}
		if reflect.TypeOf(data) != reflect.TypeOf(moduleTypes[name]) {
			return fault("unavailable")
		}
		if route, ok := data.(c.Route); ok && (route.Reason == "" || route.Primary.Kind == "" || route.Fallback.Kind == "" || route.Kind == "") {
			return fault("unavailable")
		}
		if page, ok := data.(c.Connections); ok && !validPage(page, r) {
			return fault("unavailable")
		}
		return answer(data, nil)
	}
	if m.store == nil {
		return fault("unavailable")
	}
	if !m.edit.TryLock() {
		return fault("busy")
	}
	defer m.edit.Unlock()
	p, e := m.store.Active(ctx)
	if e != nil || p.Validate() != nil {
		return fault("unavailable")
	}
	if p.Revision != m.base {
		m.adoptActive(p)
	}
	m.sequence = max(m.sequence, m.base)
	switch name {
	case "config.get", "backup.export":
		return answer(p, nil)
	case "servers.list":
		return answer(c.Servers{Servers: p.Servers}, nil)
	case "rules.list":
		return answer(c.Rules{Rules: p.Rules}, nil)
	case "config.rollback":
		if r.Revision != m.base || m.draft != nil || m.urls != nil && m.urls.pending != nil {
			return fault("conflict")
		}
		return answer(m.store.Rollback(ctx, m.base))
	}
	rev := m.base
	if m.draft != nil {
		rev = m.draft.Revision
	}
	switch name {
	case addMethod, replaceMethod, rulesImportMethod, importMethod, "config.save", "backup.import", "config.diff", "config.cancel", "config.apply":
		if r.Revision != rev {
			return fault("conflict")
		}
	default:
		return fault("unavailable")
	}
	if gate, ok := m.store.(interface{ DraftEditable() bool }); ok && name != "config.diff" && !gate.DraftEditable() {
		return fault("busy")
	}
	current := &p
	if m.draft != nil {
		current = m.draft
	}
	if name == addMethod || name == replaceMethod {
		if !m.access.Allowed(ctx, sid, "config.save") || (name == replaceMethod && !m.access.Allowed(ctx, sid, refreshMethod)) {
			return fault("forbidden")
		}
		if current.ID != p.ID {
			return fault("conflict")
		}
		return m.stageSubscriptionURL(ctx, r, *current)
	}
	if name == rulesImportMethod {
		if !m.access.Allowed(ctx, sid, "config.save") {
			return fault("forbidden")
		}
		if current.ID != p.ID {
			return fault("conflict")
		}
		return m.stageNikkiRules(ctx, *current)
	}
	if name == importMethod {
		return m.importNikki(ctx, sid, r, *current, p.ID)
	}
	if name == "config.save" || name == "backup.import" {
		if name == "config.save" && (r.Profile.ID != p.ID || r.Profile.Revision != rev) {
			return fault("conflict")
		}
		changed := !slices.Equal(current.Subscriptions, r.Profile.Subscriptions) || current.ID != r.Profile.ID && len(r.Profile.Subscriptions) > 0
		if (changed || subscriptionInventoryChanged(current.Servers, r.Profile.Servers)) && !m.access.Allowed(ctx, sid, refreshMethod) {
			return fault("forbidden")
		}
		if m.refresh != nil && !m.acceptProxyRefs(p, *current, *r.Profile, name == "backup.import") {
			return fault("invalid_profile")
		}
		if m.sequence >= (1<<53)-1 || ctx.Err() != nil {
			return fault("unavailable")
		}
		m.sequence++
		r.Profile.Revision = m.sequence
		if current.ID != r.Profile.ID {
			m.cancelURLs()
		} else if changed && m.urls != nil && m.urls.pending != nil {
			m.urls.pending.Retain(r.Profile.Subscriptions)
		}
		m.pruneProxyDraft(*r.Profile)
		m.draft = r.Profile
		return answer(c.Draft{Revision: m.sequence}, nil)
	}
	if m.draft == nil {
		return fault("conflict")
	}
	switch name {
	case "config.diff":
		return answer(c.Diff{Active: p, Draft: *m.draft}, nil)
	case "config.cancel":
		m.pruneProxyDraft(p)
		m.cancelURLs()
		m.draft = nil
		return answer(c.Revision{Revision: m.base}, nil)
	default:
		if err := m.persistURLs(*m.draft); err != nil {
			return answer(nil, err)
		}
		tx, err := m.store.Commit(ctx, m.base, *m.draft)
		if err == nil && tx.State == "COMMITTED" {
			m.draft = nil
		}
		return answer(tx, err)
	}
}

func validPage(p c.Connections, r c.Request) bool {
	if p.Connections == nil || len(p.Connections) > r.Limit || len(p.Removed) > r.Limit || p.Total < len(p.Connections) || p.Cursor != "" && !model.ValidID(p.Cursor) {
		return false
	}
	if p.BaseCursor != "" && (p.BaseCursor != r.Since || p.Cursor == "") || p.BaseCursor == "" && len(p.Removed) > 0 {
		return false
	}
	seen := map[string]bool{}
	for _, row := range p.Connections {
		if !model.ValidID(row.ID) || seen[row.ID] {
			return false
		}
		seen[row.ID] = true
	}
	for _, id := range p.Removed {
		if !model.ValidID(id) || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}
