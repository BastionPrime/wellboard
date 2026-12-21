package migration

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestUpgradeCapacity104(t *testing.T) {
	f := footprint104{installed: 72 << 20, entries: 217}
	const copies int64 = 64 << 20
	for _, block := range []int64{512, 4096, 65536} {
		fs := unix.Statfs_t{Bsize: block}
		required := f.installed + copies + migrationData104 + recoveryMargin104 + (f.entries+2048)*block
		fs.Bavail = uint64(required / block)
		if f.fits(fs, copies) || !f.fits(fs, 0) {
			t.Fatal("wrong threshold before copying", block)
		}
		fs.Bavail++
		if !f.fits(fs, copies) {
			t.Fatal("one extra block must suffice", block)
		}
		fs.Bavail -= uint64(copies / block)
		if !f.fits(fs, 0) {
			t.Fatal("counted recovery kit twice", block)
		}
		fs.Bavail--
		if f.fits(fs, 0) {
			t.Fatal("lost space before handoff", block)
		}
		fs.Bavail = uint64((f.installed+copies+recoveryMargin104)/block + 1)
		if f.fits(fs, copies) {
			t.Fatal("no room for data", block)
		}
	}
	fs := unix.Statfs_t{Bsize: 4096, Bavail: 1 << 20}
	if f.fits(fs, -1) || f.fits(fs, 1<<62) || (footprint104{}).fits(fs, 0) {
		t.Fatal("invalid sizes")
	}
	for _, b := range []int64{0, 1, 1 << 30} {
		fs.Bsize = b
		if f.fits(fs, 0) {
			t.Fatal("invalid block size", b)
		}
	}
}

func TestUpgradeMetadata104(t *testing.T) {
	const input = `info:
  name: wellboard
  version: 1.0.5-r86
  arch: aarch64_cortex-a53
  installed-size: 6000
paths:
  - name: usr/bin
    files:
      - name: client
        size: 6028
`
	pkg := package104{name: "wellboard", version: "1.0.5-r86", arch: bpiArch104}
	var f footprint104
	if f.add([]byte(input), pkg) != nil || f.installed != 6028 || f.entries != 2 {
		t.Fatal("missed file bytes", f)
	}
	if f.add([]byte(strings.Replace(input, "6028", "5999", 1)), pkg) != nil || f.installed != 12028 || f.entries != 4 {
		t.Fatal("missed installed size", f)
	}
	for _, item := range [][2]string{{"6000", "0"}, {"6000", "-1"}, {"6000", "1073741825"}, {"6028", "-1"}, {"installed-size", "different"}, {"r86", "r99"}, {"wellboard", "other"}, {"aarch64_cortex-a53", "x86_64"}, {"6028", "1073741824"}, {"files:", "other:"}} {
		before := f
		if f.add([]byte(strings.Replace(input, item[0], item[1], 1)), pkg) == nil || before != f {
			t.Fatal("accepted invalid metadata", item)
		}
	}
}

func TestUpgradeBudget104(t *testing.T) {
	f := footprint104{installed: 71 << 20, entries: 256}
	fs := unix.Statfs_t{Bsize: 4096, Bavail: 1 << 20}
	copies := int64(64 << 20)
	b, err := upgradeBudget104(fs, f, copies)
	if err != nil || b.Required != uint64((71+64+200+48+8+9)<<20)+4096 || b.Available != 1<<32 {
		t.Fatal(b, err)
	}
	fs.Bavail = b.Required/4096 - 1
	if got, err := upgradeBudget104(fs, f, copies); err != ErrUpgradeSpace104 || got.Required != b.Required || !f.fits(fs, copies) {
		t.Fatal("archive not reserved", got, err)
	}
	fs.Bavail++
	if _, err := upgradeBudget104(fs, f, copies); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []int64{-1, 0, 1 << 30, 1 << 62} {
		if _, err := upgradeBudget104(fs, f, bad); err == nil {
			t.Fatal(bad)
		}
	}
	fs.Bsize = 0
	if _, err := upgradeBudget104(fs, f, copies); err == nil {
		t.Fatal("invalid block size")
	}
}

func TestUpgradeMounts104(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"etc/config", "etc/init.d", "etc/rc.d", "etc/apk", "etc/wellboard", "lib/apk/db", "usr/bin", "usr/libexec", "usr/share", "www"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := upgradeMounts104(root); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(root, "www")
	if os.Remove(dest) != nil || upgradeMounts104(root) == nil {
		t.Fatal("missing path")
	}
	if os.Symlink("usr", dest) != nil || upgradeMounts104(root) == nil {
		t.Fatal("linked destination")
	}
}
