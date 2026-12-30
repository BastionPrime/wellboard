package migration

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/store"
)

func nikkiPageFixture(t *testing.T) (string, string, string, string) {
	t.Helper()
	parent := t.TempDir()
	root, key := filepath.Join(parent, "root"), filepath.Join(parent, "private")
	dir := filepath.Join(root, nikkiPageDir)
	manualUCIMust(t, os.MkdirAll(dir, 0755))
	manualUCIMust(t, os.Mkdir(key, 0700))
	app := filepath.Join(dir, "app.js")
	manualUCIMust(t, os.WriteFile(app, []byte("// original\n"), 0644))
	manualUCIMust(t, os.Chmod(app, 0644))
	return root, key, app, filepath.Join(key, nikkiPageStage)
}

func TestManualNikkiPageJournal(t *testing.T) {
	root, key, app, _ := nikkiPageFixture(t)
	manualUCIMust(t, os.Chmod(filepath.Dir(root), 0700))
	private := func(name string) string {
		p := filepath.Join(filepath.Dir(root), name)
		manualUCIMust(t, os.Mkdir(p, 0700))
		return p
	}
	manualUCIMust(t, os.WriteFile(filepath.Join(key, "uci.key"), bytes.Repeat([]byte("b"), 64), 0600))
	j := manualJournal{Root: root, Services: fixtureServicePlan(t, key), Backup: private("backup"), Slot: private("slot"), Archive: private("archive"), Scratch: private("scratch"), Kit: private("kit"), Receipt: private("receipt"), ProgramSHA: strings.Repeat("a", 64), ControllerSHA: strings.Repeat("b", 64), Pin: strings.Repeat("c", 64)}
	encoded, err := json.Marshal(j)
	manualUCIMust(t, err)
	var fields map[string]json.RawMessage
	manualUCIMust(t, json.Unmarshal(encoded, &fields))
	if _, present := fields["NikkiPage"]; present || j.checkNikkiPage() != nil {
		t.Fatal("legacy journal changed")
	}
	for _, v := range []string{"!", "YQ==\n", base64.StdEncoding.EncodeToString(make([]byte, nikkiPageLimit+1))} {
		j.NikkiPage = v
		if j.validRecord(key, journalProduct) || writeManualJournal(key, j) == nil {
			t.Fatal("invalid page accepted")
		}
	}
	custom := bytes.Repeat([]byte("custom-ui-123456"), nikkiPageLimit/16)
	manualUCIMust(t, os.WriteFile(app, custom, 0644))
	j.NikkiPage, err = captureNikkiPage(root)
	manualUCIMust(t, err)
	if j.NikkiPage != base64.StdEncoding.EncodeToString(custom) || !validNikkiPage(j.NikkiPage) {
		t.Fatal("page changed on capture")
	}
	manualUCIMust(t, writeManualJournal(key, j))
	raw, err := os.ReadFile(filepath.Join(key, "journal.wbk"))
	manualUCIMust(t, err)
	if len(raw) >= journalLimit || bytes.Contains(raw, custom[:16]) || bytes.Contains(raw, []byte(j.NikkiPage[:40])) {
		t.Fatal("invalid on-disk journal")
	}
	got, err := readManualJournal(key)
	manualUCIMust(t, err)
	if got != j || got.checkNikkiPage() != nil {
		t.Fatal("page missing from protected rollback journal")
	}
	manualUCIMust(t, os.WriteFile(app, []byte("// user edit\n"), 0644))
	if got.checkNikkiPage() == nil || got.restoreNikkiPage(key, func() error { return nil }) == nil {
		t.Fatal("accepted an unrelated live edit")
	}
	if data, err := os.ReadFile(app); err != nil || string(data) != "// user edit\n" {
		t.Fatal("overwrote a newer edit")
	}
}

func TestManualNikkiPageCapture(t *testing.T) {
	for _, kind := range []string{"missing", "empty", "oversized", "writable", "symlink", "hardlink", "parent symlink", "unsafe ancestor"} {
		t.Run(kind, func(t *testing.T) {
			root, _, app, _ := nikkiPageFixture(t)
			switch kind {
			case "missing":
				manualUCIMust(t, os.Remove(app))
			case "empty":
				manualUCIMust(t, os.Truncate(app, 0))
			case "oversized":
				manualUCIMust(t, os.Truncate(app, nikkiPageLimit+1))
			case "writable":
				manualUCIMust(t, os.Chmod(app, 0664))
			case "symlink":
				manualUCIMust(t, os.Rename(app, app+".old"))
				manualUCIMust(t, os.Symlink(app+".old", app))
			case "hardlink":
				manualUCIMust(t, os.Link(app, app+".alias"))
			case "parent symlink":
				dir := filepath.Dir(app)
				manualUCIMust(t, os.Rename(dir, dir+".old"))
				manualUCIMust(t, os.Symlink(dir+".old", dir))
			case "unsafe ancestor":
				manualUCIMust(t, os.Chmod(filepath.Join(root, "www"), 0777))
			}
			if _, err := captureNikkiPage(root); err == nil {
				t.Fatal("accepted unsafe page")
			}
		})
	}
}

func TestManualNikkiPageReturn(t *testing.T) {
	factory, custom := []byte("// original\n"), []byte("// saved customization\n")
	for _, kind := range []string{"normal", "before exchange", "after exchange", "foreign staged", "concurrent edit", "symlink", "missing", "lost guard"} {
		t.Run(kind, func(t *testing.T) {
			root, key, app, stage := nikkiPageFixture(t)
			foreign := []byte("// newer edit\n")
			write := func(p string, data []byte) {
				manualUCIMust(t, os.WriteFile(p, data, 0644))
				manualUCIMust(t, os.Chmod(p, 0644))
			}
			check := func(p string, want []byte) {
				t.Helper()
				if b, e := readNikkiPage(p); e != nil || !bytes.Equal(b, want) {
					t.Fatal("unexpected file content or mode")
				}
			}
			write(app+".bak", foreign)
			defer check(app+".bak", foreign)
			switch kind {
			case "before exchange":
				write(stage, custom)
			case "after exchange":
				write(stage, factory)
				write(app, custom)
			case "foreign staged":
				write(stage, foreign)
			case "symlink":
				manualUCIMust(t, os.Symlink(app, stage))
			case "missing":
				manualUCIMust(t, os.Remove(app))
			}
			changed := false
			guard := func() error {
				if kind == "lost guard" {
					return ErrSnapshot
				}
				if kind == "concurrent edit" && !changed && !keepMissing(stage) {
					write(app, foreign)
					changed = true
				}
				return nil
			}
			run := func() error { return exchangeNikkiPage(root, key, custom, store.Digest(factory), guard) }
			err := run()
			switch kind {
			case "normal", "before exchange", "after exchange":
				manualUCIMust(t, err)
				check(app, custom)
				manualUCINotCreated(t, stage)
				first, err := os.Lstat(app)
				manualUCIMust(t, err)
				manualUCIMust(t, run())
				last, err := os.Lstat(app)
				if err != nil || !os.SameFile(first, last) {
					t.Fatal("unnecessary second publication")
				}
			case "missing":
				if !errors.Is(err, ErrAPKConfigConflict) {
					t.Fatal("accepted missing factory page")
				}
				manualUCINotCreated(t, app)
			case "concurrent edit":
				if err == nil || !changed {
					t.Fatal("accepted a concurrent edit")
				}
				check(app, foreign)
			default:
				if err == nil {
					t.Fatal("unsafe return succeeded")
				}
				check(app, factory)
				if kind == "foreign staged" {
					check(stage, foreign)
				}
			}
		})
	}
}
