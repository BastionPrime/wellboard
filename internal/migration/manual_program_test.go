package migration

import (
	"archive/tar"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

type manualProgramFixtureEntry struct {
	name       string
	mode       int64
	kind       byte
	data, link string
	uid, gid   int
}

func manualProgramArchive(t *testing.T, path string, entries []manualProgramFixtureEntry) string {
	t.Helper()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	manualUCIMust(t, err)
	h := sha256.New()
	w := tar.NewWriter(io.MultiWriter(f, h))
	for _, e := range entries {
		manualUCIMust(t, w.WriteHeader(&tar.Header{Name: e.name, Mode: e.mode, Typeflag: e.kind, Size: int64(len(e.data)), Linkname: e.link, Uid: e.uid, Gid: e.gid}))
		_, err := w.Write([]byte(e.data))
		manualUCIMust(t, err)
	}
	manualUCIMust(t, w.Close())
	manualUCIMust(t, f.Close())
	return fmt.Sprintf("%x", h.Sum(nil))
}

func TestManualProgramReturn(t *testing.T) {
	parent := t.TempDir()
	manualUCIMust(t, os.Chmod(parent, 0700))
	backup := filepath.Join(parent, "backup")
	manualUCIMust(t, os.Mkdir(backup, 0700))
	var program []manualProgramFixtureEntry
	addFile := func(name string, mode int64) {
		program = append(program, manualProgramFixtureEntry{name: name, mode: mode, kind: tar.TypeReg, data: "synthetic fixture " + name + "\n"})
	}
	for _, name := range []string{"usr/bin/wellboard", "usr/bin/wellboard-core", "etc/init.d/wellboard", "etc/init.d/wellboard-core"} {
		addFile(name, 0755)
	}
	for _, name := range []string{"usr/share/luci/menu.d/luci-app-wellboard.json", "usr/share/rpcd/acl.d/luci-app-wellboard.json"} {
		addFile(name, 0644)
	}
	for _, dir := range []string{"usr/share/wellboard/templates/", "www/luci-static/resources/view/wellboard/", "www/wellboard/"} {
		program = append(program, manualProgramFixtureEntry{name: dir, mode: 0755, kind: tar.TypeDir})
	}
	for i := 0; i < 6; i++ {
		program = append(program, manualProgramFixtureEntry{name: fmt.Sprintf("www/wellboard/assets%d/", i), mode: 0755, kind: tar.TypeDir})
	}
	for i := 0; i < 18; i++ {
		addFile(fmt.Sprintf("usr/share/wellboard/templates/fixture%d.yaml", i), 0644)
		name := fmt.Sprintf("www/luci-static/resources/view/wellboard/fixture%d.js", i)
		if i == 0 {
			name = "www/luci-static/resources/view/wellboard/redirect.js"
		}
		addFile(name, 0644)
	}
	for i := 0; i < 19; i++ {
		addFile(fmt.Sprintf("www/wellboard/assets%d/fixture%d.html", i%6, i), 0644)
	}
	for _, name := range []string{"etc/rc.d/K10wellboard", "etc/rc.d/S99wellboard"} {
		program = append(program, manualProgramFixtureEntry{name: name, mode: 0777, kind: tar.TypeSymlink, link: "../init.d/wellboard"})
	}
	for i := range program {
		e := &program[i]
		switch {
		case e.name == "etc/init.d/wellboard" || e.name == "www/luci-static/resources/view/wellboard/redirect.js":
			e.uid, e.gid = 999, 986
		case strings.HasPrefix(e.name, "usr/share/wellboard/templates/"):
			e.uid, e.gid = 1002, 1002
		}
	}
	controller := []manualProgramFixtureEntry{{name: "usr/share/ucode/luci/controller/admin/wellboard.uc", mode: 0644, kind: tar.TypeReg, data: "// synthetic controller\n"}}
	programSHA := manualProgramArchive(t, filepath.Join(backup, "program.tar"), program)
	controllerSHA := manualProgramArchive(t, filepath.Join(backup, "controller.tar"), controller)
	all := append(append([]manualProgramFixtureEntry(nil), program...), controller...)
	stopped := func() error { return nil }
	t.Run("mixed owners on isolated tmpfs", func(t *testing.T) {
		mode := os.Getenv("WB_TEST_MOVE_OWNER")
		if mode != "limited" && mode != "normal" {
			t.Skip("requires disposable root-owned tmpfs")
		}
		var fs syscall.Statfs_t
		if os.Geteuid() != 0 || syscall.Statfs(parent, &fs) != nil || fs.Type != 0x01021994 {
			t.Fatal("not a root tmpfs fixture")
		}
		root := filepath.Join(parent, "mixed")
		slot := filepath.Join(parent, "mixed-slot")
		for _, dir := range []string{root, slot} {
			manualUCIMust(t, os.Mkdir(dir, 0700))
		}
		manualUCIMust(t, returnManualProgram(root, backup, programSHA, controllerSHA, stopped))
		var owners int
		before := map[string]os.FileInfo{}
		for _, e := range all {
			path := filepath.Join(root, e.name)
			if e.uid != 0 {
				manualUCIMust(t, os.Lchown(path, e.uid, e.gid))
				owners++
				if e.kind == tar.TypeDir {
					t.Cleanup(func() { manualUCIMust(t, os.Lchown(path, 0, 0)) })
				}
			}
			st, err := os.Lstat(path)
			manualUCIMust(t, err)
			before[path] = st
		}
		check := func() {
			report, err := inspectManualProgram(root, backup, programSHA, controllerSHA)
			if err != nil || report.LegacyOwners != owners {
				t.Fatalf("inspection %+v %v", report, err)
			}
			for path, st := range before {
				now, err := os.Lstat(path)
				if err != nil || !os.SameFile(st, now) {
					t.Fatal("replaced entry")
				}
			}
		}
		check()
		if mode == "limited" {
			if moveManualProgram(root, backup, slot, programSHA, controllerSHA, false, stopped) == nil {
				t.Fatal("unexpected success without write access")
			}
			entries, err := os.ReadDir(slot)
			if err != nil || len(entries) != 0 {
				t.Fatal("touched payload before checking permissions")
			}
			check()
			return
		}
		for n := 1; n <= 12; n++ {
			guard := func() error {
				entries, e := os.ReadDir(slot)
				if e != nil || len(entries) == n {
					return ErrSnapshot
				}
				return nil
			}
			if err := moveManualProgram(root, backup, slot, programSHA, controllerSHA, false, guard); !errors.Is(err, ErrSnapshot) {
				t.Fatalf("guard: %v", err)
			}
			entries, err := os.ReadDir(slot)
			if err != nil || len(entries) != n {
				t.Fatalf("stopped after %d expected %d", len(entries), n)
			}
			manualUCIMust(t, moveManualProgram(root, backup, slot, programSHA, controllerSHA, true, stopped))
			check()
		}
		t.Logf("all 12 interruption points, %d original inodes, %d non-root owners", len(before), owners)
	})
	busy := errors.New("synthetic guard refusal")
	t.Run("read-only inventory", func(t *testing.T) {
		fixture := t.TempDir()
		manualUCIMust(t, os.Chmod(fixture, 0700))
		root := filepath.Join(fixture, "live")
		manualUCIMust(t, os.Mkdir(root, 0700))
		normal := slices.Clone(program)
		for i := range normal {
			normal[i].uid = 0
			normal[i].gid = 0
		}
		pin := manualProgramArchive(t, filepath.Join(fixture, "program.tar"), normal)
		cpin := manualProgramArchive(t, filepath.Join(fixture, "controller.tar"), controller)
		if _, err := inspectManualProgram(root, fixture, pin, cpin); err == nil {
			t.Fatal("accepted missing installation")
		}
		manualUCINotCreated(t, filepath.Join(root, "etc"))
		manualUCIMust(t, returnManualProgram(root, fixture, pin, cpin, stopped))
		report, err := inspectManualProgram(root, fixture, pin, cpin)
		if err != nil || report != (ManualProgramReport{Files: 62, Directories: 9, Links: 2, InventoryOnly: true}) {
			t.Fatalf("bad report %+v %v", report, err)
		}
		if _, err := inspectManualProgram(root, backup, programSHA, controllerSHA); err == nil {
			t.Fatal("ignored different owner metadata")
		}
		t.Run("indexed cycle", func(t *testing.T) { testManualInstallCycle(t, fixture, pin, cpin) })
		testManualProgramMoves(t, fixture, pin, cpin, append(slices.Clone(normal), controller...))
		testManualInstallRollback(t, fixture, pin, cpin)
		link := filepath.Join(root, "etc/rc.d/S99wellboard")
		manualUCIMust(t, os.Remove(link))
		if _, err := inspectManualProgram(root, fixture, pin, cpin); err == nil {
			t.Fatal("ignored missing link")
		}
		manualUCINotCreated(t, link)
	})
	for _, tc := range []struct {
		name, path string
		uid        int
	}{
		{"wrong binary owner", "usr/bin/wellboard", 999},
		{"wrong init owner", "etc/init.d/wellboard", 1002},
		{"wrong template owner", "usr/share/wellboard/templates/fixture0.yaml", 999},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := filepath.Join(parent, tc.name)
			manualUCIMust(t, os.Mkdir(root, 0700))
			badBackup := t.TempDir()
			manualUCIMust(t, os.Chmod(badBackup, 0700))
			bad := slices.Clone(program)
			i := slices.IndexFunc(bad, func(e manualProgramFixtureEntry) bool { return e.name == tc.path })
			if i < 0 {
				t.Fatal("missing owner fixture")
			}
			bad[i].uid = tc.uid
			badSHA := manualProgramArchive(t, filepath.Join(badBackup, "program.tar"), bad)
			csha := manualProgramArchive(t, filepath.Join(badBackup, "controller.tar"), controller)
			if returnManualProgram(root, badBackup, badSHA, csha, stopped) == nil {
				t.Fatal("accepted invalid archive owner")
			}
			entries, err := os.ReadDir(root)
			manualUCIMust(t, err)
			if len(entries) != 0 {
				t.Fatal("invalid archive owner caused publication")
			}
		})
	}
	t.Run("unexpected core autostart", func(t *testing.T) {
		root := filepath.Join(parent, "extra-boot")
		dir := filepath.Join(root, "etc/rc.d")
		manualUCIMust(t, os.MkdirAll(dir, 0755))
		extra := filepath.Join(dir, "S98wellboard-core")
		manualUCIMust(t, os.Symlink("../init.d/wellboard-core", extra))
		if returnManualProgram(root, backup, programSHA, controllerSHA, stopped) == nil {
			t.Fatal("accepted extra autostart")
		}
		manualUCINotCreated(t, filepath.Join(root, "usr/bin/wellboard"))
		if target, err := os.Readlink(extra); err != nil || target != "../init.d/wellboard-core" {
			t.Fatal("changed other link")
		}
	})
	t.Run("resume before start link", func(t *testing.T) {
		root := filepath.Join(parent, "after-kill-link")
		manualUCIMust(t, os.Mkdir(root, 0700))
		kill := filepath.Join(root, "etc/rc.d/K10wellboard")
		start := filepath.Join(root, "etc/rc.d/S99wellboard")
		guard := func() error {
			if _, err := os.Lstat(kill); err == nil {
				return busy
			}
			return nil
		}
		if returnManualProgram(root, backup, programSHA, controllerSHA, guard) == nil {
			t.Fatal("ignored guard")
		}
		manualUCINotCreated(t, start)
		before, err := os.Lstat(kill)
		manualUCIMust(t, err)
		manualUCIMust(t, returnManualProgram(root, backup, programSHA, controllerSHA, stopped))
		now, err := os.Lstat(kill)
		if err != nil || !os.SameFile(before, now) {
			t.Fatal("replaced first link")
		}
		if target, err := os.Readlink(start); err != nil || target != "../init.d/wellboard" {
			t.Fatal("missing start link")
		}
	})
	for _, scenario := range []string{"return and repeat", "wrong program SHA", "wrong controller SHA", "nil guard", "guard error", "foreign file", "foreign symlink", "interrupted before autostart"} {
		t.Run(scenario, func(t *testing.T) {
			root := filepath.Join(parent, scenario)
			manualUCIMust(t, os.Mkdir(root, 0700))
			psha, csha, guard := programSHA, controllerSHA, stopped
			conflict := filepath.Join(root, controller[0].name)
			switch scenario {
			case "wrong program SHA":
				psha = controllerSHA
			case "wrong controller SHA":
				csha = programSHA
			case "nil guard":
				guard = nil
			case "guard error":
				guard = func() error { return busy }
			case "foreign file", "foreign symlink":
				manualUCIMust(t, os.MkdirAll(filepath.Dir(conflict), 0755))
				if scenario == "foreign file" {
					manualUCIMust(t, os.WriteFile(conflict, []byte("foreign fixture"), 0644))
				} else {
					manualUCIMust(t, os.Symlink("missing-fixture", conflict))
				}
			case "interrupted before autostart":
				guard = func() error {
					if _, err := os.Lstat(filepath.Join(root, "usr/bin/wellboard")); !os.IsNotExist(err) {
						return busy
					}
					return nil
				}
			}
			err := returnManualProgram(root, backup, psha, csha, guard)
			if scenario != "return and repeat" {
				if err == nil {
					t.Fatal("unsafe program return succeeded")
				}
				for _, name := range []string{"etc/rc.d/K10wellboard", "etc/rc.d/S99wellboard"} {
					manualUCINotCreated(t, filepath.Join(root, name))
				}
				if scenario == "interrupted before autostart" {
					if _, err := os.Lstat(filepath.Join(root, "usr/bin/wellboard")); err != nil {
						t.Fatal("guard never reached interruption point")
					}
					manualUCIMust(t, returnManualProgram(root, backup, programSHA, controllerSHA, stopped))
					return
				}
				for _, e := range all {
					path := filepath.Join(root, e.name)
					if path == conflict && (scenario == "foreign file" || scenario == "foreign symlink") {
						continue
					}
					manualUCINotCreated(t, path)
				}
				if scenario == "foreign file" {
					data, err := os.ReadFile(conflict)
					if err != nil || string(data) != "foreign fixture" {
						t.Fatal("foreign file modified")
					}
				}
				if scenario == "foreign symlink" {
					target, err := os.Readlink(conflict)
					if err != nil || target != "missing-fixture" {
						t.Fatal("foreign link modified")
					}
					manualUCINotCreated(t, filepath.Join(filepath.Dir(conflict), target))
				}
				return
			}
			manualUCIMust(t, err)
			check := func() map[string]os.FileInfo {
				t.Helper()
				infos := map[string]os.FileInfo{}
				manualUCIMust(t, filepath.Walk(root, func(_ string, st os.FileInfo, err error) error {
					if err != nil {
						return err
					}
					owner, ok := st.Sys().(*syscall.Stat_t)
					if !ok || owner.Uid != uint32(os.Geteuid()) || owner.Gid != uint32(os.Getegid()) {
						t.Fatal("restored entry has incorrect owner")
					}
					return nil
				}))
				for _, e := range all {
					path := filepath.Join(root, e.name)
					st, err := os.Lstat(path)
					manualUCIMust(t, err)
					switch e.kind {
					case tar.TypeDir:
						if !st.IsDir() || st.Mode().Perm() != os.FileMode(e.mode) {
							t.Fatal("incorrect directory")
						}
					case tar.TypeSymlink:
						if st.Mode()&os.ModeSymlink == 0 {
							t.Fatal("missing boot link")
						}
						target, err := os.Readlink(path)
						if err != nil || target != e.link {
							t.Fatal("incorrect boot link")
						}
					case tar.TypeReg:
						if !st.Mode().IsRegular() || st.Mode().Perm() != os.FileMode(e.mode) {
							t.Fatal("incorrect regular file mode")
						}
						data, err := os.ReadFile(path)
						if err != nil || string(data) != e.data {
							t.Fatal("incorrect restored file")
						}
					}
					infos[path] = st
				}
				return infos
			}
			before := check()
			manualUCIMust(t, returnManualProgram(root, backup, programSHA, controllerSHA, stopped))
			for path, st := range check() {
				if !os.SameFile(st, before[path]) {
					t.Fatal("repeat replaced restored entry")
				}
			}
		})
	}
}

func testManualProgramMoves(t *testing.T, backup, programSHA, controllerSHA string, all []manualProgramFixtureEntry) {
	t.Helper()
	const binary = "usr/bin/wellboard"
	const start = "etc/rc.d/S99wellboard"
	const stop = "etc/rc.d/K10wellboard"
	const bak = "usr/bin/wellboard.bak"
	const foreign = "unrelated fixture"
	busy := errors.New("synthetic stop guard refusal")
	stopped := func() error { return nil }
	for _, scenario := range []string{"move and repeat", "interrupted move", "foreign slot entry", "unexpected web content", "live conflict on restore"} {
		t.Run(scenario, func(t *testing.T) {
			parent := t.TempDir()
			manualUCIMust(t, os.Chmod(parent, 0700))
			root, slot := filepath.Join(parent, "live"), filepath.Join(parent, "slot")
			for _, dir := range []string{root, slot} {
				manualUCIMust(t, os.Mkdir(dir, 0700))
			}
			manualUCIMust(t, returnManualProgram(root, backup, programSHA, controllerSHA, stopped))
			bakPath := filepath.Join(root, bak)
			manualUCIMust(t, os.WriteFile(bakPath, []byte(foreign), 0600))
			original := make(map[string]os.FileInfo, len(all)+1)
			for _, e := range all {
				name := strings.TrimSuffix(e.name, "/")
				st, err := os.Lstat(filepath.Join(root, name))
				manualUCIMust(t, err)
				original[name] = st
			}
			st, err := os.Lstat(bakPath)
			manualUCIMust(t, err)
			original[bak] = st
			present := func(name string) bool {
				t.Helper()
				_, err := os.Lstat(filepath.Join(root, name))
				if os.IsNotExist(err) {
					return false
				}
				manualUCIMust(t, err)
				return true
			}
			checkBak := func() {
				t.Helper()
				st, err := os.Lstat(bakPath)
				manualUCIMust(t, err)
				data, err := os.ReadFile(bakPath)
				if err != nil || string(data) != foreign || !os.SameFile(st, original[bak]) {
					t.Fatal("unrelated .bak was changed")
				}
			}
			checkLive := func() {
				t.Helper()
				got, err := inspectManualProgram(root, backup, programSHA, controllerSHA)
				if err != nil || got != (ManualProgramReport{Files: 62, Directories: 9, Links: 2, InventoryOnly: true}) {
					t.Fatal("live program does not match archive inventory")
				}
				for name, before := range original {
					now, err := os.Lstat(filepath.Join(root, name))
					if err != nil || !os.SameFile(before, now) {
						t.Fatalf("inode changed: %s", name)
					}
				}
				checkBak()
			}
			move := func(restore bool, guard func() error) error {
				return moveManualProgram(root, backup, slot, programSHA, controllerSHA, restore, guard)
			}
			if scenario == "foreign slot entry" || scenario == "unexpected web content" {
				path := filepath.Join(slot, "foreign")
				if scenario == "unexpected web content" {
					path = filepath.Join(root, "www/wellboard", "foreign.html")
				}
				manualUCIMust(t, os.WriteFile(path, []byte(foreign), 0600))
				if move(false, stopped) == nil {
					t.Fatal("moved program with an unexpected entry")
				}
				data, err := os.ReadFile(path)
				if err != nil || string(data) != foreign {
					t.Fatal("unexpected entry was not preserved")
				}
				manualUCIMust(t, os.Remove(path))
				checkLive()
				entries, err := os.ReadDir(slot)
				manualUCIMust(t, err)
				if len(entries) != 0 {
					t.Fatal("preflight moved entries into the slot")
				}
				return
			}
			units := []string{
				start, stop, binary, "usr/bin/wellboard-core", "etc/init.d/wellboard", "etc/init.d/wellboard-core",
				"usr/share/luci/menu.d/luci-app-wellboard.json", "usr/share/rpcd/acl.d/luci-app-wellboard.json",
				"usr/share/ucode/luci/controller/admin/wellboard.uc", "usr/share/wellboard/templates",
				"www/luci-static/resources/view/wellboard", "www/wellboard",
			}
			var parkedOrder, restoredOrder []string
			observe := func(order *[]string, live bool) {
				for _, name := range units {
					if present(name) == live && !slices.Contains(*order, name) {
						*order = append(*order, name)
					}
				}
			}
			var sawStartFirst bool
			parkGuard := func() error {
				observe(&parkedOrder, false)
				if !present(start) && present(stop) {
					sawStartFirst = true
				}
				if present(start) && !present(stop) {
					t.Error("stop link was parked before the start link")
					return busy
				}
				for name := range original {
					if name != start && name != stop && name != bak && !present(name) && (present(start) || present(stop)) {
						t.Error("program payload was parked while a boot link remained live")
						return busy
					}
				}
				if scenario == "interrupted move" && !present(binary) {
					return busy
				}
				return nil
			}
			err = move(false, parkGuard)
			if !sawStartFirst {
				t.Error("guard did not observe the start link parked first")
			}
			if scenario == "interrupted move" {
				if err == nil || present(binary) || present(start) || present(stop) {
					t.Fatal("did not interrupt parking after the binary was moved")
				}
				manualUCIMust(t, move(true, stopped))
				checkLive()
				return
			}
			manualUCIMust(t, err)
			checkParked := func() {
				t.Helper()
				for name := range original {
					if name != bak {
						manualUCINotCreated(t, filepath.Join(root, name))
					}
				}
				found := make(map[string]bool)
				manualUCIMust(t, filepath.WalkDir(slot, func(path string, _ os.DirEntry, err error) error {
					if err != nil || path == slot {
						return err
					}
					st, err := os.Lstat(path)
					if err != nil {
						return err
					}
					for name, before := range original {
						if name != bak && os.SameFile(st, before) {
							found[name] = true
						}
					}
					return nil
				}))
				if len(found) != len(all) {
					t.Fatal("slot does not contain every original program inode")
				}
				checkBak()
			}
			checkParked()
			if scenario == "live conflict on restore" {
				path := filepath.Join(root, binary)
				manualUCIMust(t, os.MkdirAll(filepath.Dir(path), 0755))
				manualUCIMust(t, os.WriteFile(path, []byte(foreign), 0755))
				before, err := os.Lstat(path)
				manualUCIMust(t, err)
				if move(true, stopped) == nil {
					t.Fatal("restore accepted a live conflict")
				}
				now, err := os.Lstat(path)
				manualUCIMust(t, err)
				data, err := os.ReadFile(path)
				if err != nil || string(data) != foreign || !os.SameFile(before, now) {
					t.Fatal("restore overwrote the conflict")
				}
				manualUCIMust(t, os.Remove(path))
				checkParked()
			} else {
				manualUCIMust(t, move(false, stopped))
				checkParked()
			}
			observe(&parkedOrder, false)
			var sawStopFirst bool
			restoreGuard := func() error {
				observe(&restoredOrder, true)
				if present(stop) && !present(start) {
					sawStopFirst = true
				}
				if present(start) && !present(stop) {
					t.Error("start link was restored before the stop link")
					return busy
				}
				if present(stop) || present(start) {
					for name := range original {
						if name != start && name != stop && !present(name) {
							t.Error("boot link was restored before all program payload")
							return busy
						}
					}
				}
				return nil
			}
			manualUCIMust(t, move(true, restoreGuard))
			if !sawStopFirst {
				t.Error("guard did not observe the stop link restored first")
			}
			observe(&restoredOrder, true)
			if len(parkedOrder) != len(units) {
				t.Fatal("parking did not move all program units")
			}
			slices.Reverse(parkedOrder)
			if !slices.Equal(restoredOrder, parkedOrder) {
				t.Fatal("program units were not restored in reverse order")
			}
			checkLive()
			manualUCIMust(t, move(true, stopped))
			checkLive()
		})
	}
}

func testManualInstallRollback(t *testing.T, backup, programSHA, controllerSHA string) {
	t.Helper()
	refused := errors.New("synthetic rollback refusal")
	stopped := func() error { return nil }
	for _, scenario := range []string{"package restore fails", "linked pending config", "unreadable baseline", "wrong program pin", "wrong controller pin", "damaged data", "guard fails", "firewall fails", "database changes during firewall"} {
		t.Run(scenario, func(t *testing.T) {
			parent := t.TempDir()
			manualUCIMust(t, os.Chmod(parent, 0700))
			root, slot := filepath.Join(parent, "live"), filepath.Join(parent, "slot")
			archive, key, scratch := filepath.Join(parent, "archive"), filepath.Join(parent, "key"), filepath.Join(parent, "scratch")
			for _, dir := range []string{root, slot, archive, key, scratch} {
				manualUCIMust(t, os.Mkdir(dir, 0700))
			}
			manualUCIMust(t, returnManualProgram(root, backup, programSHA, controllerSHA, stopped))
			etc, _ := manualTreeFixture(t)
			for _, name := range []string{"config", "nikki", "wellboard"} {
				manualUCIMust(t, os.Rename(filepath.Join(etc, name), filepath.Join(root, "etc", name)))
			}
			etc = filepath.Join(root, "etc")
			baseline := manualCrashBaseline()
			for name, data := range map[string][]byte{"etc/apk/arch": baseline.arch, "etc/apk/world": baseline.world, "lib/apk/db/installed": baseline.db} {
				path := filepath.Join(root, name)
				manualUCIMust(t, os.MkdirAll(filepath.Dir(path), 0700))
				manualUCIMust(t, os.WriteFile(path, data, 0600))
			}
			_, err := runManualUCI(etc, archive, key, true)
			manualUCIMust(t, err)
			_, err = runManualPair(etc, archive, key, true)
			manualUCIMust(t, err)
			manualUCIMust(t, moveManualProgram(root, backup, slot, programSHA, controllerSHA, false, stopped))
			for _, name := range []string{"config/nikki", "nikki", "wellboard"} {
				manualUCIMust(t, os.RemoveAll(filepath.Join(etc, name)))
			}
			checkNoBoot := func() {
				t.Helper()
				for _, name := range []string{"K10wellboard", "S99wellboard"} {
					manualUCINotCreated(t, filepath.Join(etc, "rc.d", name))
				}
			}
			checkNoBoot()
			psha, csha, guard := programSHA, controllerSHA, stopped
			switch scenario {
			case "package restore fails":
				manualUCIMust(t, os.WriteFile(filepath.Join(etc, "apk/world"), []byte("candidate\n"), 0600))
			case "wrong program pin":
				psha = controllerSHA
			case "wrong controller pin":
				csha = programSHA
			case "guard fails":
				guard = func() error { return refused }
			case "linked pending config":
				manualUCIMust(t, os.WriteFile(filepath.Join(etc, "apk/world"), []byte("candidate\n"), 0600))
				manualUCIMust(t, os.Symlink("missing", filepath.Join(etc, "config/nikki.apk-new")))
			case "unreadable baseline":
				manualUCIMust(t, os.Remove(filepath.Join(etc, "apk/world")))
			case "damaged data":
				manualUCIMust(t, os.WriteFile(filepath.Join(etc, "apk/world"), []byte("candidate\n"), 0600))

				path := filepath.Join(archive, "data.wbk")
				data, err := os.ReadFile(path)
				manualUCIMust(t, err)
				if len(data) == 0 {
					t.Fatal("empty data fixture")
				}
				data[len(data)-1] ^= 1
				manualUCIMust(t, os.WriteFile(path, data, 0600))
			}
			calls := 0
			restorePackages := func() error {
				calls++
				checkNoBoot()
				if scenario == "package restore fails" {
					return refused
				}
				return nil
			}
			repairs := 0
			firewall := func(check func() error) error {
				repairs++
				checkNoBoot()
				manualUCIMust(t, check())
				if scenario == "database changes during firewall" {
					return os.WriteFile(filepath.Join(etc, "apk/world"), []byte("changed\n"), 0600)
				}
				return refused
			}
			if rollbackManualInstall(root, backup, slot, psha, csha, archive, key, scratch, baseline, guard, restorePackages, firewall) == nil {
				t.Fatal("rollback accepted a failing prerequisite")
			}
			checkNoBoot()
			if scenario == "firewall fails" || scenario == "database changes during firewall" {
				if repairs != 1 || calls != 0 {
					t.Fatal("wrong firewall phase")
				}
				for _, name := range []string{"config/nikki", "nikki", "wellboard"} {
					manualUCINotCreated(t, filepath.Join(etc, name))
				}
			} else if repairs != 0 {
				t.Fatal("premature firewall reload")
			}
			switch scenario {
			case "package restore fails":
				if calls != 1 {
					t.Fatalf("expected one package restore attempt, got %d", calls)
				}
			case "wrong program pin", "wrong controller pin", "guard fails", "linked pending config", "unreadable baseline", "damaged data":
				if calls != 0 {
					t.Fatal("called package restore before preflight passed")
				}
			}
		})
	}
}
