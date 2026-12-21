package migration

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wellboard/wellboard/internal/backup"
)

// Negative tests for Restore104: every refusal must return ErrSnapshot with a
// zero inventory and must never leave a partial directory behind. The fixture
// is a synthetically sealed 1.0.4 snapshot; no real data, no secrets printed.

var restore104Pass = []byte("wb104 restore negative passphrase")

func temp104(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return dir
}

// seal104 builds a validly sealed 1.0.4 snapshot (Schema 3, Entities equal to
// state.json, identity plus two templates), optionally mutates it, writes it
// into dir and returns the archive and a fresh destination path. Opening the
// sealed archive back guards the fixture, so refusals below are never vacuous.
func seal104(t *testing.T, dir, name string, mutate func(backup.Bundle) backup.Bundle) (archive, dest string) {
	t.Helper()
	identity := []byte("1234567890 " + strings.Repeat("ba", 32))
	state := []byte(`{"version":3,"sources":[{"id":"s","url":"https://example.invalid/feed"}]}`)
	secrets := map[string][]byte{
		"identity":   identity,
		"state.json": state,
	}
	secrets["template:custom"] = []byte("proxies: []\n")
	secrets["template:providers/TestList"] = []byte("providers: []\n")
	b := backup.Bundle{
		Schema:   3,
		Product:  "1.0.4",
		Created:  time.Now(),
		Entities: json.RawMessage(state),
		Secrets:  secrets,
	}
	if mutate != nil {
		b = mutate(b)
	}
	sealed, err := backup.Seal(b, restore104Pass)
	if err != nil {
		t.Fatalf("seal fixture: %s", err)
	}
	if _, err = backup.Open(sealed, restore104Pass); err != nil {
		t.Fatalf("fixture does not open: %s", err)
	}
	archive = filepath.Join(dir, name)
	if err = os.WriteFile(archive, sealed, 0600); err != nil {
		t.Fatal(err)
	}
	return archive, filepath.Join(dir, "out-"+strings.TrimSuffix(name, filepath.Ext(name)))
}

func mustRefuse104(t *testing.T, archive, dest string) {
	t.Helper()
	inv, err := Restore104(archive, dest, restore104Pass)
	if !errors.Is(err, ErrSnapshot) {
		t.Fatalf("want ErrSnapshot, got %v (inventory %+v)", err, inv)
	}
	if inv != (Inventory104{}) {
		t.Fatalf("non-zero inventory on refusal: %+v", inv)
	}
}

func TestRestore104Refusals(t *testing.T) {
	unknown := func(b backup.Bundle) backup.Bundle {
		b.Secrets["mystery"] = []byte("unexpected")
		return b
	}
	mismatch := func(b backup.Bundle) backup.Bundle {
		b.Secrets["state.json"] = []byte(`{"version":3,"sources":[{"id":"other","url":"https://example.invalid/other"}]}`)
		return b
	}

	t.Run("path outside private directory", func(t *testing.T) {
		dir := temp104(t)
		archive, _ := seal104(t, dir, "wb104.bin", nil)
		link := filepath.Join(dir, "link")
		if err := os.Symlink(dir, link); err != nil {
			t.Fatal(err)
		}
		// Destination reached through a symlink resolves outside the private dir.
		mustRefuse104(t, archive, filepath.Join(link, "out"))
		pub := filepath.Join(dir, "pub")
		if err := os.Mkdir(pub, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(pub, 0755); err != nil {
			t.Fatal(err)
		}
		// Archive kept outside any 0700 directory.
		pubArchive, _ := seal104(t, pub, "wb104.bin", nil)
		mustRefuse104(t, pubArchive, filepath.Join(dir, "out-pub"))
		// Relative destination is outside every private directory.
		mustRefuse104(t, archive, "relative-out")
	})

	t.Run("template outside snapshot", func(t *testing.T) {
		dir := temp104(t)
		archive, dest := seal104(t, dir, "unsafe.bin", func(b backup.Bundle) backup.Bundle {
			b.Secrets["template:providers/../../../outside"] = []byte("test")
			return b
		})
		mustRefuse104(t, archive, dest)
		if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
			t.Fatal("unexpected restore output")
		}
	})

	t.Run("unknown secret", func(t *testing.T) {
		dir := temp104(t)
		archive, dest := seal104(t, dir, "wb104.bin", unknown)
		mustRefuse104(t, archive, dest)
	})

	t.Run("wrong version", func(t *testing.T) {
		dir := temp104(t)
		for name, mutate := range map[string]func(backup.Bundle) backup.Bundle{
			"schema":  func(b backup.Bundle) backup.Bundle { b.Schema = 2; return b },
			"product": func(b backup.Bundle) backup.Bundle { b.Product = "1.0.5"; return b },
		} {
			t.Run(name, func(t *testing.T) {
				archive, dest := seal104(t, dir, name+".bin", mutate)
				mustRefuse104(t, archive, dest)
			})
		}
	})

	t.Run("entities vs state.json", func(t *testing.T) {
		dir := temp104(t)
		archive, dest := seal104(t, dir, "wb104.bin", mismatch)
		mustRefuse104(t, archive, dest)
	})

	t.Run("symlink instead of target", func(t *testing.T) {
		dir := temp104(t)
		archive, dest := seal104(t, dir, "wb104.bin", nil)
		target := filepath.Join(dir, "elsewhere")
		if err := os.WriteFile(target, []byte("keep me\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, dest); err != nil {
			t.Fatal(err)
		}
		mustRefuse104(t, archive, dest)
		kept, err := os.ReadFile(target)
		if err != nil || string(kept) != "keep me\n" {
			t.Fatalf("symlink target damaged: %q %v", kept, err)
		}
	})

	t.Run("no partial directory", func(t *testing.T) {
		dir := temp104(t)
		for name, mutate := range map[string]func(backup.Bundle) backup.Bundle{
			"unknown-secret":    unknown,
			"entities-mismatch": mismatch,
		} {
			t.Run(name, func(t *testing.T) {
				archive, dest := seal104(t, dir, "wb104-"+name+".bin", mutate)
				mustRefuse104(t, archive, dest)
				if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("destination exists after refusal: %v", err)
				}
				entries, err := os.ReadDir(dir)
				if err != nil {
					t.Fatal(err)
				}
				for _, entry := range entries {
					if strings.HasPrefix(entry.Name(), ".restore104-") {
						t.Fatalf("staging leftover after refusal: %s", entry.Name())
					}
				}
			})
		}
	})
}
