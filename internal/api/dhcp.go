package api

import (
	"context"

	"github.com/wellboard/wellboard/internal/apply"
	"github.com/wellboard/wellboard/internal/model"
)

func (m *Manager) DHCPReady() bool {
	if !m.edit.TryLock() {
		return false
	}
	defer m.edit.Unlock()
	return m.draft == nil && (m.urls == nil || m.urls.pending == nil)
}

func (m *Manager) RebindDHCP(ctx context.Context, plan apply.Plan, base uint64, previous, digest string, verify func() error) error {
	st, ok := m.store.(apply.Adapter[model.Profile, model.ApplyTransaction])
	if !ok || verify == nil || ctx.Err() != nil || !m.edit.TryLock() {
		return apply.ErrBusy
	}
	defer m.edit.Unlock()
	if !st.DraftEditable() || m.draft != nil || m.urls != nil && m.urls.pending != nil {
		return apply.ErrBusy
	}
	prior, err := st.Active(ctx)
	if err != nil || prior.Revision != base || prior.Validate() != nil {
		return apply.ErrRevision
	}
	if err := verify(); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	_, err = st.Manager.Rebind(base, plan, previous, digest)
	current, e := st.Active(context.Background())
	if e != nil || !st.DraftEditable() || current.ID != prior.ID || current.Validate() != nil {
		return apply.ErrTransaction
	}
	if current.Revision != m.base {
		m.adoptActive(current)
	}
	if err != nil {
		return err
	}
	if current.Revision != base+1 {
		return apply.ErrRevision
	}
	return nil
}
