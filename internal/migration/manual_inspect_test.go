package migration

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestManualInspection(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "kit")
	for _, sub := range []string{"etc/apk", "lib/apk/db", "etc/config", "kit"} {
		if err := os.MkdirAll(filepath.Join(root, sub), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("etc/apk/arch", bpiArch104+"\n")
	write("etc/apk/world", "nikki\nluci-app-nikki\nluci-i18n-nikki-ru\nmihomo-alpha\n")
	write("lib/apk/db/installed", manualDB104(manualFixture104)+"P:busybox\np:cmd:flock\n\n")
	files := manualKit()
	if len(files) != 5 || files["packages.adb"] != manualIndexDigest {
		t.Fatal("wrong kit")
	}
	for name := range files {
		write("kit/"+name, name)
		files[name] = fmt.Sprintf("%x", sha256.Sum256([]byte(name)))
	}
	if err := checkManualKit(dir, manualKit()); err != ErrAPKKit {
		t.Fatal("placeholder digests accepted")
	}
	for _, pending := range []string{"", "nikki", "wellboard"} {
		if pending != "" {
			write("etc/config/"+pending+".apk-new", "private")
		}
		got, err := inspectManual(root, dir, files)
		want := ManualReport{InventoryOnly: true, Packages: 4, IndexVerified: true, Engine: "mihomo-alpha", NikkiConfigPending: pending != "", WellboardConfigPending: pending == "wellboard"}
		if err != nil || got != want {
			t.Fatalf("got %+v, %v", got, err)
		}
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	reject := func(want error) {
		t.Helper()
		report, err := inspectManual(root, dir, files)
		if err != want || report != (ManualReport{}) {
			t.Fatalf("expected %v, got %+v %v", want, report, err)
		}
	}
	index := filepath.Join(dir, "packages.adb")
	extra := filepath.Join(dir, "extra")
	other := filepath.Join(root, "outside")
	before, err := manualKitSnapshot(dir, files)
	must(err)
	must(os.Rename(index, other))
	write("kit/packages.adb", "packages.adb")
	after, err := manualKitSnapshot(dir, files)
	must(err)
	if before["packages.adb"] == after["packages.adb"] {
		t.Fatal("same-size replacement not detected")
	}
	must(os.Remove(other))
	write("kit/extra", "x")
	reject(ErrAPKKit)
	must(os.Remove(extra))
	must(os.Chmod(dir, 0755))
	reject(ErrAPKKit)
	must(os.Chmod(dir, 0700))
	must(os.Chmod(index, 0666))
	reject(ErrAPKKit)
	must(os.Chmod(index, 0600))
	must(os.Link(index, other))
	reject(ErrAPKKit)
	must(os.Remove(index))
	reject(ErrAPKKit)
	must(os.Symlink(other, index))
	reject(ErrAPKKit)
	must(os.Remove(index))
	must(os.Rename(other, index))
	write("kit/packages.adb", "tampered")
	reject(ErrAPKKit)
	write("kit/packages.adb", "packages.adb")
	path := filepath.Join(root, "etc/config/nikki.apk-new")
	must(os.Chmod(path, 0620))
	reject(ErrAPKInventory)
	must(os.Chmod(path, 0600))
	must(os.Link(path, other))
	reject(ErrAPKInventory)
	must(os.Remove(other))
	must(os.Remove(path))
	must(os.Symlink(index, path))
	reject(ErrAPKInventory)
	must(os.Remove(path))
	must(os.Mkdir(path, 0700))
	reject(ErrAPKInventory)
	must(os.Remove(path))
	write("etc/apk/arch", bpiArch104+"\nx86_64\n")
	reject(ErrAPKInventory)
	write("etc/apk/arch", bpiArch104+"\n")
	must(os.Chmod(filepath.Join(root, "etc/apk/world"), 0666))
	reject(ErrAPKInventory)
}
func TestManualMalformedWorld(t *testing.T) {
	db := []byte(manualDB104(manualFixture104))
	world := "nikki\nluci-app-nikki\nluci-i18n-nikki-ru\nmihomo-alpha\n"
	for _, suffix := range []string{"\n", "libc", "foo\x00\n", "!nikki\n", "luci-app-nikki><Q1abc=\n", "mihomo-alpha~1\n", "nikki@edge\n", "libc \n"} {
		if _, err := manualInventory(db, []byte(world+suffix)); err != ErrAPKInventory {
			t.Errorf("accepted %q", suffix)
		}
	}
}
