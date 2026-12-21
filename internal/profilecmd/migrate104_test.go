package profilecmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/apply"
	"github.com/wellboard/wellboard/internal/cli"
	"github.com/wellboard/wellboard/internal/migration"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
)

type bootstrap104 struct {
	apply.Runtime
	h       helper
	healthy bool
}

func (r bootstrap104) Validate(_ context.Context, p apply.Plan) error {
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return r.h.run("probe", bytes.NewReader(data), io.Discard)
}
func (r bootstrap104) Health(_ context.Context, _ apply.Plan) error {
	if !r.healthy {
		return errors.New("test: offline")
	}
	return nil
}

func TestMigrateInitial104(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "old")
	dest := filepath.Join(root, "new")
	archive := filepath.Join(root, "archive")
	if os.Chmod(root, 0700) != nil || os.Mkdir(src, 0700) != nil {
		t.Fatal("fixture")
	}
	raw := `{"version":3,"settings":{"default_policy":{"type":"direct"}},
 "sources":[{"id":"feed","name":"Feed","url":"https://feed.example.invalid/private-url","kind":"subscription","enabled":true}],
 "servers":[{"id":"s1","name":"One","source_id":"feed","type":"ss","raw":{"name":"One","type":"ss","server":"192.0.2.1","port":443,"password":"private-proxy","cipher":"aes-128-gcm"}}],
 "groups":[{"id":"pool","name":"Pool","type":"fallback","members":["s1"]}],
 "routes":[{"id":"r","name":"Web","enabled":true,"providers":["ai"],"target":{"type":"group","id":"pool"}}]}`
	pass := "private-synthetic-password"
	for name, data := range map[string]string{"state.json": raw, "hwid": "synthetic-hwid-104\n" + strings.Repeat("ba", 32) + "\n"} {
		if err := os.WriteFile(filepath.Join(src, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := migration.Backup104(src, archive, []byte(pass)); err != nil {
		t.Fatal(err)
	}
	h, _ := fixture(t)
	preview, err := initialTopology([]byte(`{"interface":[{"interface":"lan","l3_device":"br-lan","up":true},{"interface":"wan","l3_device":"pppoe-wan","up":true},{"interface":"wanb","l3_device":"eth1","up":true}]}`))
	if err != nil {
		t.Fatal(err)
	}
	preview.mwan = true
	preview.tables = [2]int{1, 3}
	for _, mode := range []string{"failed-check", "drift", "success", "existing"} {
		seen, checks := 0, 0
		inspect := func(context.Context) (setupPreview, error) {
			seen++
			next := preview
			if mode == "drift" && seen == 2 {
				next.tables[1] = 7
			}
			return next, nil
		}
		check := func(_ context.Context, stage string) error {
			checks++
			if _, err := os.Stat(dest); !os.IsNotExist(err) {
				t.Fatal("published before preflight")
			}
			for _, name := range []string{"baseline.json", "network.json", "network-site.json"} {
				path := filepath.Join(stage, name)
				st, err := os.Stat(path)
				if err != nil || st.Mode().Perm() != 0600 || bytes.Contains(read(t, path), []byte("private-")) {
					t.Fatal("unsafe projection", name)
				}
			}
			if mode == "failed-check" {
				return errSetupConflict
			}
			return nil
		}
		var out bytes.Buffer
		rc := cli.RunMigration([]string{"migrate104-initial", archive, dest}, strings.NewReader(pass+"\n"), &out, func(a, d string, pw []byte) (migration.Inventory104, error) {
			return h.stageInitial(a, d, pw, "", inspect, check)
		})
		if strings.Contains(out.String(), "private-") || strings.Contains(out.String(), root) {
			t.Fatal("sensitive response")
		}
		if mode == "success" {
			if rc != 0 || seen != 2 || checks != 1 {
				t.Fatal(mode, rc, seen, checks)
			}
			continue
		}
		if rc != 1 || mode == "existing" && (seen != 0 || checks != 0) || mode == "drift" && seen != 2 || mode == "failed-check" && checks != 1 {
			t.Fatal(mode, rc, seen, checks)
		}
		entries, err := os.ReadDir(root)
		if err != nil || len(entries) != 2 && mode != "existing" {
			t.Fatal("residue")
		}
	}
	h.current = filepath.Join(dest, "sources")
	h.vault = filepath.Join(dest, "profiles")
	v := store.Vault{Root: h.vault}
	if _, err := v.Read(); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("premature journal")
	}
	baseline := read(t, filepath.Join(dest, "baseline.json"))
	p, err := cli.ReadProfile(bytes.NewReader(baseline))
	if err != nil || len(p.WanBindings) != 2 || len(p.Rules) != 1 || p.Rules[0].Action.TargetID != "pool" || p.DefaultAction.Kind != "DIRECT" || len(p.Subscriptions) != 1 {
		t.Fatal("incorrect baseline")
	}
	if err = v.WithURL(p.ID, p.Subscriptions[0].URLRef, func(u string) error {
		if u != "https://feed.example.invalid/private-url" {
			return model.ErrProfile
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var plan apply.Plan
	if json.Unmarshal(call(t, h, "resolve", baseline, true), &plan) != nil || len(plan.Sources) != 2 || plan.Sources["s1"] == "" {
		t.Fatal("pins")
	}
	plan.Profile = baseline
	var a artifacts
	if json.Unmarshal(call(t, h, "compile", encode(t, plan), true), &a) != nil || !bytes.Equal(bytes.TrimSpace(read(t, filepath.Join(dest, "network.json"))), encode(t, a.Network)) {
		t.Fatal("network plan mismatch")
	}
	change := apply.Change{Plan: plan}
	if apply.NewSafe(v, bootstrap104{h: h}, 0).Bootstrap(change, 1) == nil {
		t.Fatal("offline accepted")
	}
	if _, err = v.Read(); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("failed health committed")
	}
	if err = apply.NewSafe(v, bootstrap104{h: h, healthy: true}, 0).Bootstrap(change, 1); err != nil {
		t.Fatal(err)
	}
	journal, err := v.Read()
	if err != nil || journal.Pending || len(journal.History) != 1 || journal.Result != "COMMITTED" || v.Check(journal.History) != nil {
		t.Fatal("journal")
	}
	saved, err := v.Profile(journal.History[0])
	if err != nil {
		t.Fatal(err)
	}
	call(t, h, "probe", encode(t, apply.Plan{Profile: saved, Sources: journal.History[0].Sources}), true)
}
