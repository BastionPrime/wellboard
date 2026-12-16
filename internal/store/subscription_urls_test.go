package store_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/backup"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
)

const first = "https://one.invalid/private?marker=canary"
const second = "https://two.invalid/source"

func draft(t *testing.T, v store.Vault, id string) *store.URLDraft {
	t.Helper()
	d, err := v.BeginURLs(id)
	if err != nil {
		t.Fatal(err)
	}
	return d
}
func putURL(t *testing.T, d *store.URLDraft, raw string) string {
	t.Helper()
	r, err := d.Put(raw)
	if err != nil || len(r) != 32 || !model.ValidID(r) {
		t.Fatal("bad ref")
	}
	return r
}
func TestSubscriptionURLs(t *testing.T) {
	v := store.Vault{Root: filepath.Join(t.TempDir(), "profiles")}
	b, err := os.ReadFile("../../contracts/fixtures/acceptance-profile.json")
	var p model.Profile
	if err != nil || json.Unmarshal(b, &p) != nil {
		t.Fatal("fixture")
	}
	d := draft(t, v, p.ID)
	a := putURL(t, d, first)
	bref := putURL(t, d, second)
	if a == bref || a != putURL(t, d, first) || !d.Has(p.ID, a) || d.Has("other", a) {
		t.Fatal("draft binding")
	}
	p.Subscriptions = []model.Subscription{{ID: "sub", Name: "One", URLRef: a}, {ID: "new2", Name: "Two", URLRef: bref}}
	public, err := backup.Public(p, model.Profile.Validate)
	if err != nil {
		t.Fatal("profile export")
	}
	for _, out := range []string{string(public), fmt.Sprintf("%v %+v %#v", d, d, d)} {
		if strings.Contains(out, ".invalid") || strings.Contains(out, "canary") {
			t.Fatal("private data in output")
		}
	}
	if err = d.Commit(); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(v.Root, "subscription-urls")
	items, err := os.ReadDir(dir)
	if err != nil || len(items) != 1 {
		t.Fatal("unexpected files")
	}
	for path, mode := range map[string]os.FileMode{dir: 0700, v.Root: 0700, filepath.Join(dir, items[0].Name()): 0600} {
		st, e := os.Stat(path)
		if e != nil || st.Mode().Perm() != mode {
			t.Fatal("wrong mode")
		}
	}
	snap := store.Snapshot{ID: p.ID, Revision: p.Revision, Digest: store.Digest(public)}
	if v.Stage(snap, public, nil, nil) != nil || v.Collect([]store.Snapshot{snap}) != nil {
		t.Fatal("snapshot")
	}
	v = store.Vault{Root: v.Root}
	if got, e := v.Profile(snap); e != nil || !bytes.Equal(got, public) {
		t.Fatal("profile changed")
	}
	repeat := draft(t, v, p.ID)
	if putURL(t, repeat, second) != bref || putURL(t, repeat, first) != a || repeat.Commit() != nil {
		t.Fatal("repeat")
	}
	other := draft(t, v, "other")
	if putURL(t, other, first) == a || other.Commit() != nil {
		t.Fatal("cross-profile reuse")
	}
	pending := draft(t, v, p.ID)
	putURL(t, pending, first)
	third := putURL(t, pending, "https://three.invalid/")
	alias := *pending
	pending.Cancel()
	if alias.Commit() == nil || draft(t, v, p.ID).Has(p.ID, third) {
		t.Fatal("cancel")
	}
	for ref, want := range map[string]string{a: first, bref: second} {
		matched := false
		if v.WithURL(p.ID, ref, func(raw string) error { matched = raw == want; return nil }) != nil || !matched {
			t.Fatal("reopen")
		}
	}
	if v.WithURL(p.ID, a, func(raw string) error { return errors.New(raw) }) != store.ErrSubscriptionURL {
		t.Fatal("callback error not masked")
	}
	for _, pair := range [][2]string{{"other", a}, {p.ID, "../journal.json"}, {p.ID, third}, {"../lost", a}} {
		if v.WithURL(pair[0], pair[1], func(string) error { t.Fatal("unexpected resolution"); return nil }) == nil {
			t.Fatal("invalid lookup")
		}
	}
}
func TestSubscriptionURLConflict(t *testing.T) {
	v := store.Vault{Root: filepath.Join(t.TempDir(), "vault")}
	a, b := draft(t, v, "p"), draft(t, v, "p")
	x, y := putURL(t, a, first), putURL(t, b, second)
	if a.Commit() != nil || b.Commit() != store.ErrURLConflict {
		t.Fatal("lost update")
	}
	b.Cancel()
	d := draft(t, v, "p")
	if !d.Has("p", x) || d.Has("p", y) {
		t.Fatal("winner lost")
	}
	for _, raw := range []string{"file:///test", "../path", "https://bad.invalid/%zz"} {
		if _, e := d.Put(raw); e != store.ErrSubscriptionURL {
			t.Fatal("bad input")
		}
	}
	dir := filepath.Join(v.Root, "subscription-urls")
	file := filepath.Join(dir, store.Digest([]byte("p"))+".json")
	if os.Chmod(file, 0644) != nil {
		t.Fatal("setup")
	}
	if _, e := v.BeginURLs("p"); e == nil {
		t.Fatal("unsafe mode")
	}
	if os.Rename(file, file+".old") != nil || os.Symlink(file+".old", file) != nil {
		t.Fatal("setup")
	}
	if _, e := v.BeginURLs("p"); e == nil {
		t.Fatal("symlink")
	}
}
