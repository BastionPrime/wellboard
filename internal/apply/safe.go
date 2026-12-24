package apply

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"maps"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wellboard/wellboard/internal/coreclient"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
)

var (
	ErrBusy        = errors.New("transaction in progress or recovery required")
	ErrRevision    = errors.New("profile revision conflict")
	ErrTransaction = errors.New("unknown or expired transaction")
)

// Runtime must honor context deadlines. Validate captures baseline health and
// checks schema, Core, rules, priorities and resources without changing them.
// Install is idempotent and must also work offline after a cold start.
type Runtime interface {
	Validate(context.Context, Plan) error
	Install(context.Context, Plan) error
	Health(context.Context, Plan) error
	SafeMode(context.Context) error
}

type Plan struct {
	Profile json.RawMessage   `json:"profile"`
	Sources map[string]string `json:"sources"`
}
type Change struct {
	Plan
	Blobs             map[string][]byte
	Reason, Initiator string
}
type Status struct {
	ID           string     `json:"id"`
	ProfileID    string     `json:"profile_id"`
	BaseRevision uint64     `json:"base_revision"`
	Revision     uint64     `json:"revision"`
	State        string     `json:"state"`
	StartedAt    time.Time  `json:"started_at"`
	CompletedAt  *time.Time `json:"completed_at,omitempty"`
	Deadline     *time.Time `json:"deadline,omitempty"`
}

// SafeManager is a singleton per vault. Call Recover before serving requests.
type SafeManager struct {
	mu         sync.RWMutex
	status     atomic.Pointer[Status]
	vault      store.Vault
	runtime    Runtime
	pending    store.Snapshot
	timer      *time.Timer
	window     time.Duration
	checkpoint func(string)
}

func NewSafe(v store.Vault, r Runtime, base uint64) *SafeManager {
	m := &SafeManager{vault: v, runtime: r, window: time.Minute}
	m.status.Store(&Status{ID: "bootstrap", BaseRevision: base, Revision: base, State: "DRAFT"})
	return m
}

func (m *SafeManager) Base() uint64 { return m.status.Load().Revision }

func (m *SafeManager) Status() Status {
	s := *m.status.Load()
	if s.Deadline != nil {
		t := *s.Deadline
		s.Deadline = &t
	}
	if s.CompletedAt != nil {
		t := *s.CompletedAt
		s.CompletedAt = &t
	}
	return s
}

func (m *SafeManager) state(name string) {
	s := m.Status()
	s.State = name
	s.Deadline = nil
	switch name {
	case "WAITING_CONFIRMATION":
		d := time.Now().Add(m.window)
		s.Deadline = &d
	case "COMMITTED", "ROLLED_BACK", "RECOVERY_REQUIRED":
		t := time.Now()
		s.CompletedAt = &t
	}
	m.status.Store(&s)
	if m.checkpoint != nil {
		m.checkpoint(name)
	}
}

func prepare(c Change, rev uint64) (store.Snapshot, Plan, error) {
	var fields map[string]json.RawMessage
	var id string
	var schema int
	if len(c.Profile) > 524288 || json.Unmarshal(c.Profile, &fields) != nil || json.Unmarshal(fields["id"], &id) != nil || !model.ValidID(id) || json.Unmarshal(fields["schema_version"], &schema) != nil || schema != 1 || rev == 0 || rev >= 1<<53 {
		return store.Snapshot{}, Plan{}, errors.New("invalid profile header")
	}
	fields["revision"], _ = json.Marshal(rev)
	b, err := json.Marshal(fields)
	if err != nil {
		return store.Snapshot{}, Plan{}, err
	}
	s := store.Snapshot{ID: id, Revision: rev, Schema: schema, At: time.Now().UTC(), Reason: c.Reason, Initiator: c.Initiator, Digest: store.Digest(b), Sources: maps.Clone(c.Sources)}
	return s, Plan{b, maps.Clone(s.Sources)}, nil
}

type baselineKey struct{}
type installedKey struct{}
type rebindKey struct{}
type rebindPreviousKey struct{}

// Bootstrap records an already running, verified baseline, never a draft.
func (m *SafeManager) Bootstrap(c Change, rev uint64) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return m.BootstrapContext(ctx, c, rev)
}

// BootstrapContext shares the caller's startup deadline across staging and validation.
func (m *SafeManager) BootstrapContext(ctx context.Context, c Change, rev uint64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := m.vault.Read(); !errors.Is(err, os.ErrNotExist) {
		return errors.New("vault not empty or unreadable")
	}
	s, p, err := prepare(c, rev)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err = m.vault.Stage(s, p.Profile, c.Blobs, nil); err != nil {
		return err
	}
	if err = m.runtime.Validate(context.WithValue(ctx, baselineKey{}, true), p); err != nil {
		return err
	}
	if err = m.runtime.Health(ctx, p); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return m.vault.Write(store.Journal{History: []store.Snapshot{s}, Result: "COMMITTED"})
}

func (m *SafeManager) Restore(base uint64, steps int, actor string) (Status, error) {
	j, err := m.vault.Read()
	if err != nil {
		return m.Status(), err
	}
	if steps < 1 || steps >= len(j.History) {
		return m.Status(), errors.New("unknown snapshot")
	}
	s := j.History[steps]
	b, err := m.vault.Profile(s)
	if err != nil {
		return m.Status(), err
	}
	return m.Begin(base, Change{Plan: Plan{b, s.Sources}, Reason: "restore", Initiator: actor}, false)
}

// automatic is for trusted scheduler updates only. No request context owns the timer.
func (m *SafeManager) Begin(base uint64, c Change, automatic bool) (Status, error) {
	return m.begin(base, c, automatic, "", "")
}

// Rebind advances only the head revision, preserving the user's rollback history.
func (m *SafeManager) Rebind(base uint64, p Plan, previous, digest string) (Status, error) {
	if _, err := hex.DecodeString(previous); err != nil || len(previous) != 64 || previous == digest {
		return m.Status(), ErrRevision
	}
	if _, err := hex.DecodeString(digest); err != nil || len(digest) != 64 {
		return m.Status(), ErrRevision
	}
	return m.begin(base, Change{Plan: p, Reason: "dhcp_rebind", Initiator: "manager"}, true, previous, digest)
}

func (m *SafeManager) captureBindings(ctx context.Context, p Plan, digest string) (*map[string]string, error) {
	provider, ok := m.runtime.(interface {
		CaptureBindings(context.Context, Plan, string) (map[string]string, error)
	})
	if !ok {
		return nil, nil
	}
	values, err := provider.CaptureBindings(ctx, p, digest)
	if err != nil || values == nil {
		return nil, err
	}
	bindings := maps.Clone(values)
	return &bindings, ctx.Err()
}

func (m *SafeManager) begin(base uint64, c Change, automatic bool, previous, rebindSHA string) (Status, error) {
	rebind := rebindSHA != ""
	if !m.mu.TryLock() {
		return m.Status(), ErrBusy
	}
	defer m.mu.Unlock()
	if m.timer != nil || m.Status().State == "RECOVERY_REQUIRED" {
		return m.Status(), ErrBusy
	}
	j, err := m.vault.Read()
	if err != nil {
		return m.Status(), err
	}
	if j.Pending {
		return m.Status(), ErrBusy
	}
	if j.History[0].Revision != base || base >= (1<<53)-2 {
		return m.Status(), ErrRevision
	}
	if rebind && (j.History[0].Digest != store.Digest(c.Profile) || !maps.Equal(j.History[0].Sources, c.Sources)) {
		return m.Status(), ErrRevision
	}
	var nonce [16]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return m.Status(), err
	}
	id := hex.EncodeToString(nonce[:])

	check, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, p, err := prepare(c, base+1)
	if err != nil {
		return m.Status(), err
	}
	m.status.Store(&Status{ID: id, ProfileID: s.ID, BaseRevision: base, Revision: base + 1, StartedAt: time.Now().UTC(), State: "VALIDATING"})
	if m.checkpoint != nil {
		m.checkpoint("VALIDATING")
	}
	err = m.vault.Stage(s, p.Profile, c.Blobs, j.History)
	if err == nil {
		err = m.runtime.Validate(context.WithValue(check, rebindKey{}, rebindSHA), p)
	}
	if err == nil && rebind {
		j.RebindBindings, err = m.captureBindings(check, p, rebindSHA)
	}
	if err == nil {
		err = check.Err()
	}
	if err != nil {
		m.state("DRAFT")
		return m.Status(), errors.Join(err, m.vault.Collect(j.History))
	}

	j.RollbackRevision, j.RollbackBase = 0, 0
	j.Pending = true
	j.RebindSHA256 = rebindSHA
	j.Transaction = id
	j.CandidateID = s.ID
	j.StartedAt = m.Status().StartedAt
	j.CompletedAt = time.Time{}
	j.Result = "PREPARED"
	if err = m.vault.Write(j); err != nil {
		m.state("DRAFT")
		return m.Status(), errors.Join(err, m.vault.Collect(j.History))
	}
	m.state("PREPARED")
	j.Result = "APPLYING"
	if err = m.vault.Write(j); err != nil {
		err = errors.Join(err, m.rollback(j))
		return m.Status(), err
	}
	m.pending = s
	ctx, stop := context.WithTimeout(context.Background(), 15*time.Second)
	defer stop()
	m.state("APPLYING")
	ctx = context.WithValue(ctx, rebindPreviousKey{}, previous)
	ctx = context.WithValue(ctx, rebindKey{}, rebindSHA)
	ctx = context.WithValue(ctx, installedKey{}, new(coreclient.ManifestIdentity))
	err = m.runtime.Install(ctx, p)
	if err == nil && ctx.Err() == nil {
		m.state("HEALTH_CHECK")
		err = m.runtime.Health(ctx, p)
	}
	if err == nil {
		err = ctx.Err()
	}
	if errors.Is(err, coreclient.ErrManifestUnknown) {
		// APPLYING is already durable. Keep the pending obligation for Recover.
		err = m.emergency(err)
		return m.Status(), err
	}
	if err != nil {
		err = errors.Join(err, m.rollback(j))
		return m.Status(), err
	}
	if automatic {
		err = m.commit(j, rebind)
	} else {
		m.state("WAITING_CONFIRMATION")
		m.timer = time.AfterFunc(time.Until(*m.Status().Deadline), func() {
			m.mu.Lock()
			defer m.mu.Unlock()
			s := m.Status()
			if s.ID == id && m.timer != nil {
				_ = m.finish(s, false)
			}
		})
	}
	return m.Status(), err
}

func (m *SafeManager) Decide(id string, confirm bool) error {
	_, err := m.decision(context.Background(), id, confirm)
	return err
}
func (m *SafeManager) decision(ctx context.Context, id string, confirm bool) (Status, error) {
	if !m.mu.TryLock() {
		return Status{}, ErrBusy
	}
	defer m.mu.Unlock()
	if ctx.Err() != nil {
		return Status{}, ctx.Err()
	}
	s := m.Status()
	if m.timer == nil || s.ID != id || s.State != "WAITING_CONFIRMATION" || s.Deadline == nil {
		return Status{}, ErrTransaction
	}
	err := m.finish(s, confirm)
	return m.Status(), err
}
func (m *SafeManager) finish(s Status, confirm bool) error {
	id := s.ID
	m.timer.Stop()
	m.timer = nil
	j, err := m.vault.Read()
	if err != nil || !j.Pending || j.Transaction != id {
		return m.emergency(errors.Join(ErrTransaction, err))
	}

	if !time.Now().Before(*s.Deadline) {
		return errors.Join(ErrTransaction, m.rollback(j))
	}
	if !confirm {
		return m.rollback(j)
	}
	return m.commit(j, false)
}

func (m *SafeManager) commit(j store.Journal, rebind bool) error {
	next := j
	history := j.History
	if rebind {
		history = history[1:]
	}
	next.History = append([]store.Snapshot{m.pending}, history...)
	if len(next.History) > 6 {
		next.History = next.History[:6]
	}
	if err := m.vault.Check(next.History); err != nil {
		return errors.Join(err, m.rollback(j))
	}
	next.Pending = false
	next.RebindSHA256 = ""
	next.RebindBindings = nil
	next.Result = "COMMITTED"
	next.CompletedAt = time.Now().UTC()
	if err := m.vault.Write(next); err != nil {
		// A failed directory sync can follow a successful rename. Reassert the
		// rollback marker before changing runtime or collecting any objects.
		if e := m.vault.Write(j); e != nil {
			return m.emergency(errors.Join(err, e))
		}
		return errors.Join(err, m.rollback(j))
	}
	if !rebind && len(j.History) == len(next.History) {
		// Reclamation must never undo a durable commit. Ambiguous history
		// leaves old files in place rather than risking a broken restore.
		_ = m.vault.RetireSources(j.History[len(j.History)-1], next.Transaction)
	}
	m.state(next.Result)
	return m.collectAfterDecision(next.History)
}

func (m *SafeManager) emergency(cause error) error {
	m.state("RECOVERY_REQUIRED")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return errors.Join(cause, m.runtime.SafeMode(ctx))
}

func (m *SafeManager) rollback(j store.Journal) error {
	m.state("ROLLING_BACK")
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	s := j.History[0]
	err := m.vault.Check(j.History[:1])
	if err != nil {
		return m.emergency(err)
	}
	b, err := m.vault.Profile(s)
	if err != nil {
		return m.emergency(err)
	}
	// Reserve before any external effect. A crashed attempt may already be live;
	// never reuse its revision, even if the candidate did not reach Core.
	j.RollbackBase = s.Revision
	j.RollbackRevision = max(s.Revision+1, j.RollbackRevision) + 1
	restored, p, err := prepare(Change{Plan: Plan{b, s.Sources}, Reason: "rollback", Initiator: "manager"}, j.RollbackRevision)
	if err != nil {
		return m.emergency(err)
	}
	if j.RebindSHA256 != "" {
		if verifier, ok := m.runtime.(interface {
			VerifyRebindRecovery(context.Context, Plan, string, *map[string]string) (string, error)
		}); ok {
			digest, e := verifier.VerifyRebindRecovery(ctx, p, j.RebindSHA256, j.RebindBindings)
			if e != nil {
				return m.emergency(e)
			}
			raw, e := hex.DecodeString(digest)
			if e != nil || len(raw) != 32 || hex.EncodeToString(raw) != digest {
				return m.emergency(ErrRevision)
			}
			bindings, e := m.captureBindings(ctx, p, digest)
			if e != nil {
				return m.emergency(e)
			}
			if j.RebindBindings != nil && bindings == nil {
				return m.emergency(ErrRevision)
			}
			j.RebindBindings = bindings
			j.RebindSHA256 = digest
		}
		ctx = context.WithValue(ctx, rebindKey{}, j.RebindSHA256)
	}
	if err = m.vault.Stage(restored, p.Profile, nil, j.History); err != nil {
		return m.emergency(err)
	}
	if err = m.vault.Write(j); err != nil {
		return m.emergency(err)
	}
	if err = m.runtime.Validate(ctx, p); err != nil {
		return m.emergency(err)
	}
	ctx = context.WithValue(ctx, installedKey{}, new(coreclient.ManifestIdentity))
	if err = m.runtime.Install(ctx, p); err == nil {
		err = m.runtime.Health(ctx, p)
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		return m.emergency(err)
	}
	j.Pending = false
	j.RebindSHA256 = ""
	j.RebindBindings = nil
	j.History[0] = restored
	j.Result = "ROLLED_BACK"
	j.CompletedAt = time.Now().UTC()
	if err = m.vault.Write(j); err != nil {
		return m.emergency(err)
	}
	st := m.Status()
	st.ProfileID, st.Revision = restored.ID, restored.Revision
	m.status.Store(&st)
	m.state(j.Result)
	return m.collectAfterDecision(j.History)
}

func (m *SafeManager) collectAfterDecision(history []store.Snapshot) error {
	err := m.vault.Collect(history)
	if errors.Is(err, store.ErrRuleCleanupDeferred) {
		log.Print("wellboard: obsolete rule list cleanup deferred; retry on next collection")
		return nil
	}
	return err
}

func (m *SafeManager) Recover() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.timer != nil {
		return ErrBusy
	}
	j, err := m.vault.Read()
	if err != nil {
		return m.emergency(err)
	}
	s := j.History[0]
	st := Status{ID: j.Transaction, ProfileID: j.CandidateID, BaseRevision: s.Revision, Revision: s.Revision + 1, StartedAt: j.StartedAt, State: j.Result}
	if j.Result == "COMMITTED" {
		st.Revision = s.Revision
		st.BaseRevision = s.Revision - 1
		// A verified bootstrap has no preceding transaction or revision.
		if j.Transaction == "" {
			st.ID, st.ProfileID, st.BaseRevision, st.StartedAt = "bootstrap", s.ID, s.Revision, s.At
		}
	}
	if j.Result == "ROLLED_BACK" && j.RollbackRevision != 0 {
		st.ProfileID, st.Revision, st.BaseRevision = s.ID, s.Revision, j.RollbackBase
	}
	if !j.CompletedAt.IsZero() {
		st.CompletedAt = &j.CompletedAt
	}
	m.status.Store(&st)
	if j.Pending {
		return m.rollback(j)
	}
	if err = m.vault.Check(j.History[:1]); err != nil {
		return m.emergency(err)
	}
	return m.collectAfterDecision(j.History)
}
