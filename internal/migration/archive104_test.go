package migration

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestArchiveStage104(t *testing.T) {
	root := t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.Chmod(root, 0700))
	live, kit := filepath.Join(root, "wellboard"), filepath.Join(root, "kit")
	must(os.Mkdir(live, 0700))
	must(os.Mkdir(kit, 0700))
	initSwitchFixture104(t, live)
	original, err := dataDigest104(live)
	must(err)
	dest := filepath.Join(kit, archiveName104)
	a := archive104{password: []byte("synthetic archive 104")}
	if _, err := backup104(live, dest, a.password, strings.Repeat("0", 64)); err == nil {
		t.Fatal("wrong source digest")
	}
	if _, err := os.Lstat(dest); !os.IsNotExist(err) {
		t.Fatal("archive published for changed source")
	}
	key, err := a.stage(live, kit)
	must(err)
	rec := recoveryRecord104{Archive: key}
	if len(key) != 64 || a.inventory.Subscriptions != 2 {
		t.Fatal("bad inventory")
	}
	must(checkArchive104(live, kit, rec))
	raw, err := readLegacy(dest, maxArchive104, true)
	must(err)
	for _, marker := range [][]byte{a.password, []byte("feedA"), []byte("feedB"), []byte("synthetic-hwid")} {
		if bytes.Contains(raw, marker) {
			t.Fatal("plaintext in archive")
		}
	}
	if _, err := a.stage(live, kit); err == nil {
		t.Fatal("overwrote prior archive")
	}
	if got, err := os.ReadFile(dest); err != nil || !bytes.Equal(got, raw) {
		t.Fatal("changed prior archive")
	}
	restored := filepath.Join(root, "restored")
	if _, err := Restore104(dest, restored, []byte("different secret 104")); err == nil {
		t.Fatal("wrong password accepted")
	}
	inv, err := Restore104(dest, restored, a.password)
	must(err)
	if inv != a.inventory {
		t.Fatal("inventory drift")
	}
	for _, name := range []string{"state.json", "hwid"} {
		expected, e := os.ReadFile(filepath.Join(live, name))
		must(e)
		actual, e := os.ReadFile(filepath.Join(restored, name))
		must(e)
		if !bytes.Equal(expected, actual) {
			t.Fatal("wrong restored file", name)
		}
	}
	reject := func() {
		t.Helper()
		if checkArchive104(live, kit, rec) == nil {
			t.Fatal("accepted invalid snapshot")
		}
	}
	state := filepath.Join(live, "state.json")
	old, err := os.ReadFile(state)
	must(err)
	must(os.WriteFile(state, append(old, ' '), 0600))
	reject()
	must(os.WriteFile(state, old, 0600))
	must(os.Chmod(dest, 0644))
	reject()
	must(os.Chmod(dest, 0600))
	must(os.Link(dest, dest+".link"))
	reject()
	must(os.Remove(dest + ".link"))
	must(os.WriteFile(dest, append(raw, 'x'), 0600))
	reject()
	must(os.WriteFile(dest, raw, 0600))
	if checkArchive104(live, kit, recoveryRecord104{}) == nil {
		t.Fatal("unexpected archive accepted")
	}
	must(os.Rename(dest, dest+".saved"))
	reject()
	must(os.Symlink(dest+".saved", dest))
	reject()
	must(os.Remove(dest))
	must(checkArchive104(live, kit, recoveryRecord104{}))
	must(os.Rename(dest+".saved", dest))
	must(checkArchive104(live, kit, rec))
	if got, e := dataDigest104(live); e != nil || got != original {
		t.Fatal("live profile modified")
	}
}

func TestArchiveReceiptSize104(t *testing.T) {
	v := strings.Repeat("a", 64)
	off, on := false, true
	record := recoveryRecord104{Archive: v, Retained: v, RetainedWorld: v, Installed: v, Engine: "mihomo-alpha", Program: v, World: v, Arch: v, Services: serviceStatus104{WellBoard: &off, Nikki: &on, NikkiPolicy: v, NikkiLAN: strings.Repeat("a", 240)}}
	raw, err := json.Marshal(record)
	if err != nil || len(raw) > 1024 {
		t.Fatal("receipt exceeds read limit", len(raw), err)
	}
}
