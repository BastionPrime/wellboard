package migration

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/wellboard/wellboard/internal/model"
)

func TestPreparedSwitch104(t *testing.T) {
	root := temp104(t)
	live, kit := filepath.Join(root, "wellboard"), filepath.Join(root, "kit")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.Mkdir(live, 0700))
	must(os.Mkdir(kit, 0700))
	initSwitchFixture104(t, live)
	a := archive104{password: []byte("synthetic prepared switch 104")}
	key, err := a.stage(live, kit)
	must(err)
	off := false
	receiptRaw, err := json.Marshal(recoveryRecord104{Archive: key, Services: serviceStatus104{WellBoard: &off, Nikki: &off}})
	must(err)
	receipt, archive := filepath.Join(kit, "receipt.json"), filepath.Join(kit, archiveName104)
	must(os.WriteFile(receipt, receiptRaw, 0600))
	if token, err := prepareSwitch104(archive, live, receipt, receiptRaw, []byte("synthetic wrong password")); token != nil || !errors.Is(err, ErrSnapshot) {
		t.Fatal("wrong password accepted", err)
	}
	prepare := func(stage string, p model.Profile) error {
		raw, err := json.Marshal(p)
		if err != nil {
			return err
		}
		for name, data := range map[string][]byte{"baseline.json": raw, "network.json": []byte(`{}`), "network-site.json": []byte(`{}`)} {
			if err := write104(filepath.Join(stage, name), data); err != nil {
				return err
			}
		}
		return nil
	}
	for _, tc := range []struct{ name, changed string }{
		{"wrong path", ""}, {"close", ""}, {"archive changed", archive}, {"receipt changed", receipt},
		{"live changed", filepath.Join(live, "state.json")}, {"success", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			token, err := prepareSwitch104(archive, live, receipt, receiptRaw, a.password)
			must(err)
			defer token.Close()
			must(token.Check())
			if tc.changed != "" {
				previous, e := os.ReadFile(tc.changed)
				must(e)
				must(os.WriteFile(tc.changed, append(bytes.Clone(previous), ' '), 0600))
				refusal := token.Check()
				must(os.WriteFile(tc.changed, previous, 0600))
				if !errors.Is(refusal, ErrSnapshot) {
					t.Fatal("changed input accepted before handoff")
				}
				must(token.Check())
			}
			copyOfToken := *token
			data := token.data.Load()
			tracked := [][]byte{data.bundle.Entities, data.files["state.json"], data.files["hwid"]}
			assertCleared := func() {
				t.Helper()
				for _, b := range tracked {
					if len(b) == 0 || bytes.Count(b, []byte{0}) != len(b) {
						t.Fatal("retained decoded bytes")
					}
				}
			}
			path := archive
			if tc.name == "wrong path" {
				path += ".other"
			}
			if tc.name == "close" {
				token.Close()
			}
			checks := 0
			guard := func() error {
				checks++
				if checks == 2 && tc.changed != "" {
					b, err := os.ReadFile(tc.changed)
					must(err)
					t.Cleanup(func() { must(os.WriteFile(tc.changed, b, 0600)) })
					return os.WriteFile(tc.changed, append(bytes.Clone(b), ' '), 0600)
				}
				return nil
			}
			got, err := switchPrepared104(token, path, live, prepare, guard, nil)
			assertCleared()
			if !errors.Is(token.Check(), ErrSnapshot) {
				t.Fatal("consumed token accepted during preflight")
			}
			if tc.name == "success" {
				if err != nil || got != a.inventory || checks != 2 {
					t.Fatal("prepared exchange failed", got, err, checks)
				}
			} else {
				if !errors.Is(err, ErrSnapshot) || tc.changed != "" && checks != 2 {
					t.Fatal("unsafe exchange did not reject", err, checks)
				}
				if _, err := os.Lstat(filepath.Join(root, ".wellboard-104")); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("reserved swap slot on refusal", err)
				}
			}
			if _, err := switchPrepared104(&copyOfToken, archive, live, prepare, func() error {
				t.Fatal("consumed token reached guard")
				return nil
			}, nil); !errors.Is(err, ErrSnapshot) {
				t.Fatal("copied token was reusable", err)
			}
		})
	}
}
