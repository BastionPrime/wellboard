package apply

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
)

func TestRotationHistory(t *testing.T) {
	root := t.TempDir()
	vault := store.Vault{Root: filepath.Join(root, "profiles")}
	rt := &stubRuntime{}
	m := NewSafe(vault, rt, 0)
	dir := filepath.Join(root, "sources", "proxies")
	put := func(size int) string {
		t.Helper()
		ref, err := vault.PutProxySource([]byte(`{"test":"` + strings.Repeat("x", size) + `"}`))
		if err != nil {
			t.Fatal(err)
		}
		return ref
	}
	check := func(ref string, want bool) {
		t.Helper()
		st, err := os.Lstat(filepath.Join(dir, ref))
		if want && (err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0600) || !want && !os.IsNotExist(err) {
			t.Fatalf("unexpected proxy retention, want=%v", want)
		}
	}
	shared := put(10)
	foreign := strings.Repeat("f", 32)
	if err := os.WriteFile(filepath.Join(dir, foreign), []byte(`{"other":1}`), 0600); err != nil {
		t.Fatal(err)
	}
	staged := put(20)
	change := func(i int, ref string) Change {
		t.Helper()
		p := model.Profile{ID: fmt.Sprintf("office%d", i%2), SchemaVersion: 1, Revision: 1, DefaultAction: model.RouteAction{Kind: "DIRECT"},
			Subscriptions: []model.Subscription{{ID: "office", Name: "Office", URLRef: "url", Enabled: true}, {ID: "backup", Name: "Backup", URLRef: "second", Enabled: true}},
			Servers:       []model.ProfileServer{{ID: "a", Name: "A", Type: "vless", SubscriptionID: "office", SecretRef: ref}, {ID: "b", Name: "B", Type: "vless", SubscriptionID: "backup", SecretRef: shared, Disabled: true}},
		}
		b, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		return Change{Plan: Plan{Profile: b}, Reason: "subscription_refresh", Initiator: "scheduler"}
	}
	var refs []string
	for i := 1; i <= 12; i++ {
		ref := put(890000)
		refs = append(refs, ref)
		if i == 1 {
			if err := m.Bootstrap(change(i, ref), 1); err != nil {
				t.Fatal(err)
			}
			if err := m.Recover(); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if i == 7 {
			rt.failHealth = true
			if s, err := m.Begin(m.Base(), change(i, ref), true); err == nil || s.State != "ROLLED_BACK" {
				t.Fatal(s, err)
			}
			check(refs[0], true)
			s, err := m.Begin(m.Base(), change(i, ref), false)
			if err != nil {
				t.Fatal(err)
			}
			check(refs[0], true)
			if err = m.Decide(s.ID, false); err != nil {
				t.Fatal(err)
			}
			check(refs[0], true)
		}
		s, err := m.Begin(m.Base(), change(i, ref), i%2 == 0)
		if err != nil {
			t.Fatal(err)
		}
		if i%2 != 0 {
			if err = m.Decide(s.ID, true); err != nil {
				t.Fatal(err)
			}
		}
		for n, id := range refs {
			check(id, n >= len(refs)-6)
		}
		check(shared, true)
		check(staged, true)
		check(foreign, true)
	}
	for step := 1; step <= 5; step++ {
		s, err := m.Restore(m.Base(), step, "test")
		if err != nil {
			t.Fatal(err)
		}
		var p model.Profile
		if json.Unmarshal([]byte(rt.installed), &p) != nil || len(p.Servers) != 2 || p.Servers[0].SecretRef != refs[len(refs)-1-step] {
			t.Fatal("wrong restored revision")
		}
		for _, server := range p.Servers {
			check(server.SecretRef, true)
		}
		if err = m.Decide(s.ID, step == 5); err != nil {
			t.Fatal(err)
		}
	}
	check(refs[6], true)
}

func TestURLRotationHistory(t *testing.T) {
	v := store.Vault{Root: filepath.Join(t.TempDir(), "profiles")}
	rt := &stubRuntime{}
	m := NewSafe(v, rt, 0)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	stage := func(profile string, n int) string {
		t.Helper()
		d, err := v.BeginURLs(profile)
		must(err)
		ref, err := d.Put(fmt.Sprintf("https://feed.invalid/%d", n))
		must(err)
		must(d.Commit())
		return ref
	}
	check := func(profile, ref string, n int) {
		t.Helper()
		called := false
		err := v.WithURL(profile, ref, func(raw string) error {
			called = true
			if raw != fmt.Sprintf("https://feed.invalid/%d", n) {
				t.Fatal("wrong URL or stale reference")
			}
			return nil
		})
		if (n >= 0) != (err == nil) || called != (n >= 0) {
			t.Fatal("URL availability mismatch", n)
		}
	}
	other := stage("other", 0)
	stable := stage("p", 0)
	unused := stage("p", 50)
	var ids []string
	for i := 1; i <= 10; i++ {
		ref := stage("p", i)
		ids = append(ids, ref)
		profile := model.Profile{ID: "p", SchemaVersion: 1, Revision: 1, DefaultAction: model.RouteAction{Kind: "DIRECT"}, Subscriptions: []model.Subscription{{ID: "office", Name: "Office", URLRef: ref, Enabled: true}, {ID: "b", Name: "Backup", URLRef: stable, Enabled: false}}}
		b, err := json.Marshal(profile)
		must(err)
		c := Change{Plan: Plan{Profile: b}}
		if i == 1 {
			must(m.Bootstrap(c, 1))
			must(m.Recover())
			continue
		}
		if i == 7 {
			rt.failHealth = true
			if status, e := m.Begin(m.Base(), c, true); e == nil || status.State != "ROLLED_BACK" {
				t.Fatal("missing rollback")
			}
			check("p", ids[0], 1)
		}
		tx, err := m.Begin(m.Base(), c, false)
		must(err)
		stale, err := v.BeginURLs("p")
		must(err)
		if i >= 7 {
			check("p", ids[i-7], i-6)
		}
		must(m.Decide(tx.ID, true))
		for k, key := range ids {
			want := k + 1
			if k < i-6 {
				want = -1
			}
			check("p", key, want)
		}
		if i >= 7 {
			if stale.Commit() != store.ErrURLConflict {
				t.Fatal("stale URL index accepted")
			}
		}
		stale.Cancel()
		check("other", other, 0)
		check("p", stable, 0)
		check("p", unused, 50)
	}
	tx, err := m.Restore(m.Base(), 5, "tester")
	must(err)
	must(m.Decide(tx.ID, true))
	check("p", ids[4], 5)
}
