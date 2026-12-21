package apply

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/store"
)

type rebindRecoveryRuntime struct {
	stubRuntime
	verify func(context.Context, Plan, string) (string, error)
	step   func(context.Context, Plan, string)
	events []string
}

func (r *rebindRecoveryRuntime) VerifyRebindRecovery(ctx context.Context, p Plan, previous string, _ *map[string]string) (string, error) {
	r.events = append(r.events, "verify")
	return r.verify(ctx, p, previous)
}
func (r *rebindRecoveryRuntime) Validate(ctx context.Context, p Plan) error {
	r.step(ctx, p, "validate")
	return nil
}
func (r *rebindRecoveryRuntime) Install(ctx context.Context, p Plan) error {
	r.step(ctx, p, "install")
	return nil
}
func (r *rebindRecoveryRuntime) Health(ctx context.Context, p Plan) error {
	r.step(ctx, p, "health")
	return nil
}
func (r *rebindRecoveryRuntime) SafeMode(context.Context) error {
	r.events = append(r.events, "safe")
	return nil
}

func TestRecoverRebindProof(t *testing.T) {
	previous := store.Digest([]byte("pending artifact"))
	next := store.Digest([]byte("verified rollback artifact"))
	rejection := errors.New("synthetic proof refusal")
	for _, tc := range []struct {
		name, before, proof string
		err                 error
		corrupt             bool
		events              []string
	}{
		{"new proof", previous, next, nil, false, []string{"verify", "validate", "install", "health"}},
		{"same proof", previous, previous, nil, false, []string{"verify", "validate", "install", "health"}},
		{"refused", previous, next, rejection, false, []string{"verify", "safe"}},
		{"empty", previous, "", nil, false, []string{"verify", "safe"}},
		{"non-hex", previous, strings.Repeat("z", 64), nil, false, []string{"verify", "safe"}},
		{"vault corrupt", previous, next, nil, true, []string{"safe"}},
		{"ordinary rollback", "", "", nil, false, []string{"validate", "install", "health"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := baseline(t)
			v := m.vault
			pending, err := v.Read()
			if err != nil {
				t.Fatal(err)
			}
			pending.Pending = true
			pending.Result = "APPLYING"
			pending.Transaction = "recovery-test"
			pending.CandidateID = pending.History[0].ID
			pending.RebindSHA256 = tc.before
			if err := v.Write(pending); err != nil {
				t.Fatal(err)
			}
			if tc.corrupt {
				if err := os.WriteFile(filepath.Join(v.Root, pending.History[0].Sources["geo"]), []byte("corrupt pin"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			body, err := v.Profile(pending.History[0])
			if err != nil {
				t.Fatal(err)
			}
			_, want, err := prepare(Change{Plan: Plan{Profile: body, Sources: pending.History[0].Sources}}, 3)
			if err != nil {
				t.Fatal(err)
			}
			read := func() store.Journal {
				t.Helper()
				j, err := v.Read()
				if err != nil {
					t.Fatal(err)
				}
				return j
			}
			checkPlan := func(p Plan) {
				t.Helper()
				if !bytes.Equal(p.Profile, want.Profile) || !maps.Equal(p.Sources, want.Sources) {
					t.Error("runtime did not get the prepared rollback profile and pins")
				}
			}
			r := new(rebindRecoveryRuntime)
			r.verify = func(_ context.Context, p Plan, got string) (string, error) {
				checkPlan(p)
				if got != tc.before {
					t.Error("verifier did not get the pending SHA")
				}
				if j := read(); !reflect.DeepEqual(j, pending) {
					t.Error("rollback revision published before proof")
				}
				return tc.proof, tc.err
			}
			r.step = func(ctx context.Context, p Plan, op string) {
				r.events = append(r.events, op)
				checkPlan(p)
				if got, _ := ctx.Value(rebindKey{}).(string); got != tc.proof {
					t.Errorf("%s: wrong rebind SHA in context", op)
				}
				j := read()
				if !j.Pending || j.RebindSHA256 != tc.proof || j.RollbackBase != 1 || j.RollbackRevision != 3 || j.History[0].Revision != 1 {
					t.Errorf("%s: rollback reservation and proof not durable", op)
				}
			}
			restored := NewSafe(v, r, 0)
			err = restored.Recover()
			j := read()
			if tc.events[len(tc.events)-1] == "safe" {
				if err == nil || !reflect.DeepEqual(j, pending) {
					t.Errorf("unsafe recovery: error=%v, old pending preserved=%v", err, reflect.DeepEqual(j, pending))
				}
			} else if err != nil || j.Pending || j.Result != "ROLLED_BACK" || j.RebindSHA256 != "" || j.History[0].Revision != 3 || restored.Status().State != "ROLLED_BACK" {
				t.Errorf("rollback not finalized: error=%v, pending=%v, result=%s, revision=%d, proof cleared=%v", err, j.Pending, j.Result, j.History[0].Revision, j.RebindSHA256 == "")
			}
			if !slices.Equal(r.events, tc.events) {
				t.Errorf("runtime calls = %v, want %v", r.events, tc.events)
			}
		})
	}
}
