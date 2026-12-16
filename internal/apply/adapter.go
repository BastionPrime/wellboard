package apply

import (
	"context"
	"encoding/json"
	"errors"
	c "github.com/wellboard/wellboard/internal/contracts"
	"github.com/wellboard/wellboard/internal/model"
)

// Adapter[model.Profile, model.ApplyTransaction] implements WB-03 Store
// without requiring its separate model branch to build the legacy manager.
type Adapter[P, T any] struct {
	Manager *SafeManager
	Resolve func(context.Context, P) (Change, error)
}

func (a Adapter[P, T]) DraftEditable() bool {
	switch a.Manager.Status().State {
	case "COMMITTED", "ROLLED_BACK", "DRAFT":
		return true
	default:
		return false
	}
}

func (a Adapter[P, T]) Active(ctx context.Context) (P, error) {
	var p P
	if ctx.Err() != nil {
		return p, ctx.Err()
	}
	m := a.Manager
	if !m.mu.TryRLock() {
		return p, ErrBusy
	}
	defer m.mu.RUnlock()
	j, err := m.vault.Read()
	if err != nil {
		return p, err
	}
	b, err := m.vault.Profile(j.History[0])
	if err == nil {
		err = json.Unmarshal(b, &p)
	}
	return p, err
}

func transaction[T any](s Status, err error) (T, error) {
	var t T
	if err != nil {
		if errors.Is(err, ErrRevision) {
			return t, c.ErrConflict
		}
		return t, err
	}
	b, err := json.Marshal(s)
	if err == nil {
		err = json.Unmarshal(b, &t)
	}
	return t, err
}

func (a Adapter[P, T]) Commit(ctx context.Context, base uint64, p P) (T, error) {
	var t T
	if a.Resolve == nil {
		return t, errors.New("dependency resolver required")
	}
	c, err := a.Resolve(ctx, p)
	if err != nil {
		return t, err
	}
	c.Profile, err = json.Marshal(p)
	if err != nil {
		return t, err
	}
	if ctx.Err() != nil {
		return t, ctx.Err()
	}
	return transaction[T](a.Manager.Begin(base, c, false))
}

func (a Adapter[P, T]) Rollback(ctx context.Context, base uint64) (T, error) {
	if ctx.Err() != nil {
		var t T
		return t, ctx.Err()
	}
	return transaction[T](a.Manager.Restore(base, 1, "manager"))
}

func (m *SafeManager) Run(ctx context.Context, name string, r c.Request) (any, error) {
	s := m.Status()
	switch name {
	case "config.transaction":
	case "config.confirm", "config.abort":
		var err error
		s, err = m.decision(ctx, r.ID, name == "config.confirm")
		if errors.Is(err, ErrTransaction) {
			return nil, c.ErrConflict
		}
		if err != nil {
			return nil, err
		}
	default:
		return nil, ErrTransaction
	}
	if !model.ValidID(s.ID) || !model.ValidID(s.ProfileID) || s.StartedAt.IsZero() || s.BaseRevision == 0 || s.Revision >= 1<<53 {
		return nil, ErrTransaction
	}
	return transaction[model.ApplyTransaction](s, nil)
}
