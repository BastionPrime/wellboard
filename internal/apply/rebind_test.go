package apply

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestRebindPreservesHistory(t *testing.T) {
	m, r := baseline(t)
	for i := 2; i <= 6; i++ {
		if _, err := m.Begin(uint64(i-1), candidate(i), true); err != nil {
			t.Fatal(err)
		}
	}
	before, err := m.vault.Read()
	if err != nil || len(before.History) != 6 {
		t.Fatal(err)
	}
	plan, err := m.ConfirmedPlan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []Plan{{Profile: plan.Profile, Sources: nil}, {Profile: candidate(1).Profile, Sources: plan.Sources}} {
		if _, err := m.Rebind(6, bad, strings.Repeat("a", 64), plan.Sources["geo"]); !errors.Is(err, ErrRevision) {
			t.Fatal("wrong head allowed", err)
		}
	}
	if st, err := m.Rebind(6, plan, strings.Repeat("a", 64), plan.Sources["geo"]); err != nil || st.Revision != 7 || st.State != "COMMITTED" {
		t.Fatal(st, err)
	}
	check := func(rev uint64) {
		t.Helper()
		after, err := m.vault.Read()
		if err != nil || after.Pending || after.History[0].Revision != rev || !reflect.DeepEqual(before.History[1:], after.History[1:]) || !reflect.DeepEqual(before.History[0].Sources, after.History[0].Sources) {
			t.Fatal("lost rollback history", err)
		}
		if err := m.vault.Check(after.History); err != nil {
			t.Fatal(err)
		}
	}
	check(7)
	plan, err = m.ConfirmedPlan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	r.failHealth = true
	if st, err := m.Rebind(7, plan, strings.Repeat("a", 64), plan.Sources["geo"]); err == nil || st.Revision != 9 || st.State != "ROLLED_BACK" {
		t.Fatal(st, err)
	}
	check(9)
	if st, err := m.Restore(9, 5, "test"); err != nil || st.ProfileID != "p1" {
		t.Fatal(st, err)
	} else if err := m.Decide(st.ID, true); err != nil {
		t.Fatal(err)
	}
}
