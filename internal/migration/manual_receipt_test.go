package migration

import (
	"bytes"
	"encoding/hex"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestManualReceipt(t *testing.T) {
	baseline := manualCrashBaseline()
	baseline.nikki, baseline.wellboard = true, false
	binding := strings.Repeat("a", 64)
	other := strings.Repeat("b", 64)
	names := []string{"installed", "world", "arch", "receipt.json"}
	newDest := func(t *testing.T) string {
		t.Helper()
		parent := t.TempDir()
		manualUCIMust(t, os.Chmod(parent, 0700))
		return filepath.Join(parent, "receipt")
	}
	write := func(t *testing.T, dest string) string {
		t.Helper()
		pin, err := writeManualReceipt(dest, baseline, binding)
		if err != nil {
			t.Fatal("could not write synthetic receipt")
		}
		decoded, err := hex.DecodeString(pin)
		if err != nil || len(decoded) != 32 {
			t.Fatal("expected 64 hex characters in pin")
		}
		return pin
	}
	t.Run("round trip without overwrite", func(t *testing.T) {
		dest := newDest(t)
		pin := write(t, dest)
		st, err := os.Lstat(dest)
		manualUCIMust(t, err)
		if !st.IsDir() || st.Mode().Perm() != 0700 {
			t.Fatal("receipt directory is not private")
		}
		entries, err := os.ReadDir(dest)
		manualUCIMust(t, err)
		if len(entries) != len(names) {
			t.Fatal("unexpected receipt layout")
		}
		before := map[string]os.FileInfo{}
		for _, name := range names {
			st, err := os.Lstat(filepath.Join(dest, name))
			manualUCIMust(t, err)
			if !st.Mode().IsRegular() || st.Mode().Perm() != 0600 {
				t.Fatalf("incorrect type or mode: %s", name)
			}
			before[name] = st
		}
		for name, want := range map[string][]byte{"installed": baseline.db, "world": baseline.world, "arch": baseline.arch} {
			got, err := os.ReadFile(filepath.Join(dest, name))
			manualUCIMust(t, err)
			if string(got) != string(want) {
				t.Fatalf("wrong fixture bytes: %s", name)
			}
		}
		check := func() {
			t.Helper()
			got, err := readManualReceipt(dest, pin, binding)
			if err != nil || !reflect.DeepEqual(got, baseline) {
				t.Fatal("baseline does not round-trip exactly")
			}
		}
		check()
		if _, err := writeManualReceipt(dest, baseline, other); err == nil {
			t.Fatal("overwrote a receipt")
		}
		check()
		for name, st := range before {
			got, err := os.Lstat(filepath.Join(dest, name))
			if err != nil || !os.SameFile(got, st) {
				t.Fatalf("replaced existing file: %s", name)
			}
		}
	})
	for _, name := range names {
		t.Run("corrupt "+name, func(t *testing.T) {
			dest := newDest(t)
			pin := write(t, dest)
			path := filepath.Join(dest, name)
			data, err := os.ReadFile(path)
			manualUCIMust(t, err)
			if len(data) == 0 {
				t.Fatal("empty receipt fixture file")
			}
			data[len(data)/2] ^= 1
			manualUCIMust(t, os.WriteFile(path, data, 0600))
			if _, err := readManualReceipt(dest, pin, binding); err == nil {
				t.Fatal("accepted corrupted file")
			}
		})
	}
	for _, scenario := range []string{"wrong pin", "wrong binding", "symlink file", "symlink directory", "hardlink file", "public file", "public directory"} {
		t.Run(scenario, func(t *testing.T) {
			dest := newDest(t)
			pin := write(t, dest)
			bind := binding
			path := filepath.Join(dest, "installed")
			switch scenario {
			case "wrong pin":
				replacement := "0"
				if pin[0] == '0' {
					replacement = "1"
				}
				pin = replacement + pin[1:]
			case "wrong binding":
				bind = other
			case "symlink file":
				target := filepath.Join(filepath.Dir(dest), "original")
				manualUCIMust(t, os.Rename(path, target))
				manualUCIMust(t, os.Symlink(target, path))
			case "symlink directory":
				target := dest
				dest += "-link"
				manualUCIMust(t, os.Symlink(target, dest))
			case "hardlink file":
				manualUCIMust(t, os.Link(path, filepath.Join(filepath.Dir(dest), "linked")))
			case "public file":
				manualUCIMust(t, os.Chmod(path, 0644))
			case "public directory":
				manualUCIMust(t, os.Chmod(dest, 0755))
			}
			if _, err := readManualReceipt(dest, pin, bind); err == nil {
				t.Fatal("accepted an unsafe receipt")
			}
		})
	}
	for _, scenario := range []string{"invalid baseline", "invalid binding", "public parent"} {
		t.Run(scenario, func(t *testing.T) {
			dest := newDest(t)
			state, bind := baseline, binding
			switch scenario {
			case "invalid baseline":
				state.world = []byte("nikki\n")
			case "invalid binding":
				bind = strings.Repeat("A", 64)
			case "public parent":
				manualUCIMust(t, os.Chmod(filepath.Dir(dest), 0755))
			}
			if _, err := writeManualReceipt(dest, state, bind); err == nil {
				t.Fatal("accepted unsafe receipt input")
			}
			manualUCINotCreated(t, dest)
		})
	}
}

func TestManualReceiptPath(t *testing.T) {
	root := t.TempDir()
	manualUCIMust(t, os.Chmod(root, 0700))
	kit := filepath.Join(root, "kit")
	manualUCIMust(t, os.Mkdir(kit, 0700))
	if !manualReceiptPath(root, filepath.Join(root, "inventory"), kit) {
		t.Fatal("valid inventory refused")
	}
	for _, sub := range []string{"etc/nikki", "etc/wellboard", "lib/apk/db", "usr/bin", "www/wellboard", "kit"} {
		parent := filepath.Join(root, sub)
		manualUCIMust(t, os.MkdirAll(parent, 0700))
		if manualReceiptPath(root, filepath.Join(parent, "receipt"), kit) {
			t.Fatalf("accepted overlap %s", sub)
		}
	}
}

func TestManualReceiptLayout(t *testing.T) {
	root := t.TempDir()
	manualUCIMust(t, os.Chmod(root, 0700))
	dir := func(name string) string {
		p := filepath.Join(root, name)
		manualUCIMust(t, os.Mkdir(p, 0700))
		return p
	}
	backup, slot, archive, key, scratch, kit := dir("backup"), dir("slot"), dir("archive"), dir("key"), dir("scratch"), dir("kit")
	valid := func(dest string) bool {
		return manualReceiptLayout(root, dest, backup, slot, archive, key, scratch, kit)
	}
	dest := filepath.Join(root, "receipt")
	if !valid(dest) {
		t.Fatal("valid receipt layout rejected")
	}
	for _, path := range []string{backup, slot, archive, key, scratch, kit} {
		if valid(path) || valid(filepath.Join(path, "receipt")) {
			t.Fatalf("receipt overlap: %s", filepath.Base(path))
		}
	}
	if manualReceiptLayout(root, dest, backup, slot, archive, key, slot, kit) {
		t.Fatal("accepted shared slot and scratch")
	}
}

func TestEnsureManualReceipt(t *testing.T) {
	baseline := manualCrashBaseline()
	binding := strings.Repeat("a", 64)
	for _, scenario := range []string{"repeat", "changed binding", "changed nikki_pending", "corrupt world", "symlink world"} {
		t.Run(scenario, func(t *testing.T) {
			parent := t.TempDir()
			manualUCIMust(t, os.Chmod(parent, 0700))
			dest := filepath.Join(parent, "receipt")
			pin, err := ensureManualReceipt(dest, baseline, binding)
			manualUCIMust(t, err)
			if got, err := readManualReceipt(dest, pin, binding); err != nil || !reflect.DeepEqual(got, baseline) {
				t.Fatal("created receipt does not match the baseline")
			}

			state, bind := baseline, binding
			world := filepath.Join(dest, "world")
			switch scenario {
			case "changed binding":
				bind = strings.Repeat("b", 64)
			case "changed nikki_pending":
				state.nikki = !baseline.nikki
			case "corrupt world":
				data := bytes.Clone(baseline.world)
				data[0] ^= 1
				manualUCIMust(t, os.WriteFile(world, data, 0600))
			case "symlink world":
				manualUCIMust(t, os.Rename(world, filepath.Join(parent, "original-world")))
				manualUCIMust(t, os.Symlink("../original-world", world))
			}

			type stamp struct {
				info os.FileInfo
				data []byte
			}
			entries := make(map[string]stamp)
			for _, name := range []string{"installed", "world", "arch", "receipt.json"} {
				path := filepath.Join(dest, name)
				info, err := os.Lstat(path)
				manualUCIMust(t, err)
				var data []byte
				if info.Mode().IsRegular() {
					data, err = os.ReadFile(path)
					manualUCIMust(t, err)
				}
				entries[path] = stamp{info, data}
			}

			got, err := ensureManualReceipt(dest, state, bind)
			if scenario == "repeat" {
				if err != nil || got != pin {
					t.Fatal("repeat did not return the existing pin")
				}
			} else if err == nil {
				t.Fatal("accepted a mismatched or unsafe receipt")
			}
			for path, before := range entries {
				after, err := os.Lstat(path)
				manualUCIMust(t, err)
				if !os.SameFile(before.info, after) || before.info.Mode() != after.Mode() || !before.info.ModTime().Equal(after.ModTime()) {
					t.Fatalf("changed existing receipt entry: %s", filepath.Base(path))
				}
				if after.Mode().IsRegular() {
					data, err := os.ReadFile(path)
					if err != nil || !bytes.Equal(data, before.data) {
						t.Fatalf("rewrote receipt entry: %s", filepath.Base(path))
					}
				}
			}
			if scenario == "symlink world" {
				data, err := os.ReadFile(filepath.Join(parent, "original-world"))
				if err != nil || !bytes.Equal(data, baseline.world) {
					t.Fatal("changed the symlink target")
				}
			}
		})
	}
}
