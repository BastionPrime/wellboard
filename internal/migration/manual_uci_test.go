package migration

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

var manualUCIFiles = []struct {
	name string
	data string
	mode os.FileMode
}{
	{"nikki", "config subscription 'fixture'\n\toption name 'synthetic-nikki-source'\n", 0600},
	{"wellboard", "config wellboard 'fixture'\n\toption enabled '0'\n", 0644},
	{"nikki.apk-new", "# synthetic Nikki apk-new\r\n", 0644},
	{"wellboard.apk-new", "# synthetic WellBoard apk-new without newline", 0600},
}

func manualUCIMust(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func manualUCIFixture(t *testing.T, count int) (etc, archive, dest string, password []byte) {
	t.Helper()
	root := t.TempDir()
	manualUCIMust(t, os.Chmod(root, 0700))
	etc = filepath.Join(root, "etc")
	config := filepath.Join(etc, "config")
	private := filepath.Join(root, "backup")
	manualUCIMust(t, os.MkdirAll(config, 0755))
	manualUCIMust(t, os.Mkdir(private, 0700))
	for _, f := range manualUCIFiles[:count] {
		path := filepath.Join(config, f.name)
		manualUCIMust(t, os.WriteFile(path, []byte(f.data), f.mode))
		manualUCIMust(t, os.Chmod(path, f.mode))
	}
	return etc, filepath.Join(private, "uci.wbk"), filepath.Join(root, "restore"), []byte("synthetic manual archive passphrase")
}

func manualUCINotCreated(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("expected no output at %s: %v", filepath.Base(path), err)
	}
}

func TestManualUCIRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		name  string
		count int
	}{{"required only", 1}, {"all four", 4}} {
		t.Run(tc.name, func(t *testing.T) {
			etc, archive, dest, password := manualUCIFixture(t, tc.count)
			manualUCIMust(t, os.WriteFile(filepath.Join(etc, "config", "unrelated"), []byte("unrelated fixture"), 0600))
			manualUCIMust(t, backupManualUCI(etc, archive, password))
			st, err := os.Lstat(archive)
			manualUCIMust(t, err)
			if !st.Mode().IsRegular() || st.Mode().Perm() != 0600 {
				t.Fatal("archive must be an ordinary private file")
			}
			parent, err := os.Lstat(filepath.Dir(archive))
			manualUCIMust(t, err)
			if !parent.IsDir() || parent.Mode().Perm() != 0700 {
				t.Fatal("archive parent must have mode 0700")
			}
			raw, err := os.ReadFile(archive)
			manualUCIMust(t, err)
			if len(raw) == 0 || bytes.Contains(raw, password) {
				t.Fatal("empty archive or exposed password")
			}
			for _, f := range manualUCIFiles[:tc.count] {
				if bytes.Contains(raw, []byte(f.data)) {
					t.Fatalf("plaintext in archive: %s", f.name)
				}
			}
			if backupManualUCI(etc, archive, password) == nil {
				t.Fatal("backup accepted existing archive")
			}
			unchanged, err := os.ReadFile(archive)
			manualUCIMust(t, err)
			if !bytes.Equal(unchanged, raw) {
				t.Fatal("existing archive changed")
			}
			manualUCIMust(t, restoreManualUCI(archive, dest, password))
			entries, err := os.ReadDir(dest)
			manualUCIMust(t, err)
			if len(entries) != tc.count {
				t.Fatalf("restored %d entries, want %d", len(entries), tc.count)
			}
			for _, f := range manualUCIFiles[:tc.count] {
				path := filepath.Join(dest, f.name)
				st, err := os.Lstat(path)
				manualUCIMust(t, err)
				if !st.Mode().IsRegular() || st.Mode().Perm() != f.mode {
					t.Fatalf("wrong restored file type or mode for %s", f.name)
				}
				data, err := os.ReadFile(path)
				manualUCIMust(t, err)
				if string(data) != f.data {
					t.Fatalf("wrong restored bytes for %s", f.name)
				}
			}
		})
	}
}

func TestBackupManualUCIRejectsUnsafeInput(t *testing.T) {
	for _, name := range []string{"missing nikki", "symlink nikki", "symlink optional", "symlink config", "public parent", "symlink archive"} {
		t.Run(name, func(t *testing.T) {
			etc, archive, _, password := manualUCIFixture(t, 1)
			config := filepath.Join(etc, "config")
			nikki := filepath.Join(config, "nikki")
			switch name {
			case "missing nikki":
				manualUCIMust(t, os.Rename(nikki, filepath.Join(config, "nikki.apk-new")))
			case "symlink nikki":
				manualUCIMust(t, os.Rename(nikki, nikki+".target"))
				manualUCIMust(t, os.Symlink(nikki+".target", nikki))
			case "symlink optional":
				manualUCIMust(t, os.Symlink(nikki, filepath.Join(config, "wellboard.apk-new")))
			case "symlink config":
				manualUCIMust(t, os.Rename(config, config+".target"))
				manualUCIMust(t, os.Symlink(config+".target", config))
			case "public parent":
				manualUCIMust(t, os.Chmod(filepath.Dir(archive), 0755))
			case "symlink archive":
				manualUCIMust(t, os.Symlink(archive+".target", archive))
			}
			if backupManualUCI(etc, archive, password) == nil {
				t.Fatal("unsafe backup succeeded")
			}
			if name == "symlink archive" {
				target, err := os.Readlink(archive)
				manualUCIMust(t, err)
				if target != archive+".target" {
					t.Fatal("archive symlink changed")
				}
				manualUCINotCreated(t, target)
			} else {
				manualUCINotCreated(t, archive)
			}
		})
	}
}

func TestRestoreManualUCIRejectsUnsafeInput(t *testing.T) {
	etc, archive, root, password := manualUCIFixture(t, 1)
	manualUCIMust(t, os.Mkdir(root, 0700))
	manualUCIMust(t, backupManualUCI(etc, archive, password))
	raw, err := os.ReadFile(archive)
	manualUCIMust(t, err)
	if len(raw) < 2 {
		t.Fatal("archive too short to exercise corruption")
	}
	for i, name := range []string{"wrong password", "modified ciphertext", "truncated archive", "symlink archive", "existing directory", "symlink destination"} {
		t.Run(name, func(t *testing.T) {
			caseDir := filepath.Join(root, string(rune('a'+i)))
			manualUCIMust(t, os.Mkdir(caseDir, 0700))
			input, dest, pw := archive, filepath.Join(caseDir, "dest"), password
			switch name {
			case "wrong password":
				pw = []byte("synthetic incorrect passphrase")
			case "modified ciphertext", "truncated archive":
				input = filepath.Join(caseDir, "corrupt.wbk")
				data := bytes.Clone(raw)
				if name == "modified ciphertext" {
					marker := []byte(`"Ciphertext":"`)
					pos := bytes.Index(data, marker)
					if pos < 0 {
						t.Fatal("missing ciphertext")
					}
					pos += len(marker)
					if data[pos] == 'A' {
						data[pos] = 'B'
					} else {
						data[pos] = 'A'
					}
				} else {
					data = data[:len(data)/2]
				}
				manualUCIMust(t, os.WriteFile(input, data, 0600))
			case "symlink archive":
				input = filepath.Join(caseDir, "linked.wbk")
				manualUCIMust(t, os.Symlink(archive, input))
			case "existing directory":
				manualUCIMust(t, os.Mkdir(dest, 0700))
			case "symlink destination":
				manualUCIMust(t, os.Symlink(dest+".target", dest))
			}
			if restoreManualUCI(input, dest, pw) == nil {
				t.Fatal("unsafe restore succeeded")
			}
			switch name {
			case "existing directory":
				files, err := os.ReadDir(dest)
				manualUCIMust(t, err)
				if len(files) != 0 {
					t.Fatal("restore wrote into existing directory")
				}
			case "symlink destination":
				target, err := os.Readlink(dest)
				manualUCIMust(t, err)
				if target != dest+".target" {
					t.Fatal("restore destination symlink changed")
				}
				manualUCINotCreated(t, target)
			default:
				manualUCINotCreated(t, dest)
			}
		})
	}
}

func TestManualUCISafety(t *testing.T) {
	etc, archive, dest, password := manualUCIFixture(t, 4)
	for _, path := range []string{"/etc/config", "/etc/config/stage", "/etc/config/../config/restore", "relative"} {
		if manualUCIOutput(path) {
			t.Fatal("unsafe destination")
		}
	}
	dir := filepath.Join(etc, "config")
	a, err := manualUCIStamps(dir)
	manualUCIMust(t, err)
	path := filepath.Join(dir, "nikki")
	manualUCIMust(t, os.Rename(path, path+".old"))
	manualUCIMust(t, os.WriteFile(path, []byte(manualUCIFiles[0].data), 0600))
	b, err := manualUCIStamps(dir)
	manualUCIMust(t, err)
	if a[0] == b[0] {
		t.Fatal("undetected replacement")
	}
	manualUCIMust(t, os.Link(path, filepath.Join(dir, "link")))
	if backupManualUCI(etc, archive, password) == nil {
		t.Fatal("hardlink accepted")
	}
	manualUCINotCreated(t, archive)
	manualUCIMust(t, os.Remove(filepath.Join(dir, "link")))
	manualUCIMust(t, backupManualUCI(etc, archive, password))
	parent := filepath.Join(filepath.Dir(dest), "public")
	manualUCIMust(t, os.Mkdir(parent, 0755))
	manualUCIMust(t, os.Chmod(parent, 0755))
	if restoreManualUCI(archive, filepath.Join(parent, "restore"), password) == nil {
		t.Fatal("public restore parent")
	}
}
