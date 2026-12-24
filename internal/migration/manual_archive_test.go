package migration

import (
	"bytes"
	"maps"
	"math/rand"
	"os"
	"path/filepath"
	"testing"
)

func TestManualTreeArchive(t *testing.T) {
	etc, _ := manualTreeFixture(t)
	root := t.TempDir()
	manualUCIMust(t, os.Chmod(root, 0700))
	archive := filepath.Join(root, "tree.wbk")
	dest := filepath.Join(root, "restored")
	password := []byte("synthetic tree archive passphrase")

	const name = "wellboard/profiles/synthetic-multipart-profile.bin"
	const first = "synthetic multipart beginning marker"
	const last = "synthetic multipart ending marker"
	payload := make([]byte, (2<<20)+8192)
	_, err := rand.New(rand.NewSource(104)).Read(payload)
	manualUCIMust(t, err)
	copy(payload, first)
	copy(payload[len(payload)-len(last):], last)
	path := filepath.Join(etc, name)
	manualUCIMust(t, os.WriteFile(path, payload, 0600))
	manualUCIMust(t, os.Chmod(path, 0600))
	want, err := scanManualTree(etc)
	manualUCIMust(t, err)
	if want[name].Size != int64(len(payload)) {
		t.Fatal("scanner did not include the multipart fixture")
	}

	manualUCIMust(t, backupManualTree(etc, archive, bytes.Clone(password)))
	if err := processManualTree(archive, dest, bytes.Clone(password), func(manualTree) (map[string]bool, error) {
		return map[string]bool{"nikki": true, "wellboard": true}, nil
	}, true); err == nil {
		t.Fatal("verified missing data directory")
	}
	manualUCINotCreated(t, dest)
	entries, err := os.ReadDir(root)
	manualUCIMust(t, err)
	if len(entries) != 1 || entries[0].Name() != filepath.Base(archive) {
		t.Fatal("expected exactly one archive file")
	}
	st, err := os.Lstat(archive)
	manualUCIMust(t, err)
	if !st.Mode().IsRegular() || st.Mode().Perm() != 0600 {
		t.Fatal("expected an ordinary 0600 archive")
	}
	raw, err := os.ReadFile(archive)
	manualUCIMust(t, err)
	if len(raw) < 2 {
		t.Fatal("unexpectedly short archive")
	}
	for _, marker := range []string{first, last, name, filepath.Base(name), "nikki/run/config.yaml", "wellboard/state.json", "mode: rule\n"} {
		if bytes.Contains(raw, []byte(marker)) {
			t.Error("archive exposes a fixture name or plaintext marker")
		}
	}
	if bytes.Contains(raw, password) {
		t.Error("archive exposes the passphrase")
	}
	if backupManualTree(etc, archive, bytes.Clone(password)) == nil {
		t.Fatal("backup accepted an existing archive")
	}
	after, err := os.ReadFile(archive)
	manualUCIMust(t, err)
	if !bytes.Equal(raw, after) {
		t.Fatal("backup changed the existing archive")
	}

	manualUCIMust(t, restoreManualTree(archive, dest, bytes.Clone(password)))
	checkRestored := func() {
		t.Helper()
		got, err := scanManualTree(dest)
		manualUCIMust(t, err)
		if !maps.Equal(got, want) {
			t.Fatal("restored tree differs in paths, bytes, or modes")
		}
		for _, name := range []string{"nikki", "wellboard"} {
			st, err := os.Lstat(filepath.Join(dest, name))
			manualUCIMust(t, err)
			if !st.IsDir() {
				t.Fatal("missing restored root directory")
			}
		}
		manualUCINotCreated(t, filepath.Join(dest, "config"))
		data, err := os.ReadFile(filepath.Join(dest, name))
		manualUCIMust(t, err)
		if !bytes.Equal(data, payload) {
			t.Fatal("multipart payload changed")
		}
	}
	checkRestored()
	if restoreManualTree(archive, dest, bytes.Clone(password)) == nil {
		t.Fatal("restore accepted an existing destination")
	}
	checkRestored()

	for _, tc := range []struct {
		name   string
		modify func([]byte) []byte
	}{
		{"last byte corrupted", func(b []byte) []byte { b[len(b)-1] ^= 1; return b }},
		{"truncated", func(b []byte) []byte { return b[:len(b)-1] }},
		{"appended", func(b []byte) []byte { return append(b, 0x7f) }},
		{"wrong password", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			manualUCIMust(t, os.Chmod(dir, 0700))
			input, pw := archive, bytes.Clone(password)
			if tc.modify == nil {
				pw = []byte("synthetic incorrect tree passphrase")
			} else {
				input = filepath.Join(dir, "damaged.wbk")
				manualUCIMust(t, os.WriteFile(input, tc.modify(bytes.Clone(raw)), 0600))
			}
			output := filepath.Join(dir, "restored")
			if restoreManualTree(input, output, pw) == nil {
				t.Fatal("restore accepted unsafe input")
			}
			manualUCINotCreated(t, output)
		})
	}
}

func TestManualTreeLarge(t *testing.T) {
	if testing.Short() {
		t.Skip("large offline recovery")
	}
	etc, _ := manualTreeFixture(t)
	parent := t.TempDir()
	manualUCIMust(t, os.Chmod(parent, 0700))
	archive := filepath.Join(parent, "large.wbk")
	dest := filepath.Join(parent, "offline")
	for name, size := range map[string]int64{"geo.dat": 93793682, "other.bin": 22257473, "empty": 0} {
		p := filepath.Join(etc, "nikki/run", name)
		manualUCIMust(t, os.WriteFile(p, nil, 0600))
		manualUCIMust(t, os.Truncate(p, size))
	}
	password := []byte("synthetic large recovery test")
	manualUCIMust(t, backupManualTree(etc, archive, password))
	manualUCIMust(t, restoreManualTree(archive, dest, password))
	want, err := scanManualTree(etc)
	manualUCIMust(t, err)
	got, err := scanManualTree(dest)
	manualUCIMust(t, err)
	if !maps.Equal(want, got) {
		t.Fatal("large recovery mismatch")
	}
	manualUCINotCreated(t, filepath.Join(dest, "wellboard/hwid"))
}

func TestManualArchiveScope(t *testing.T) {
	_, tree := manualTreeFixture(t)
	for name, entry := range tree {
		if entry.Digest == "" {
			entry.Mode |= os.ModeDir
			tree[name] = entry
		}
	}
	if _, err := tree.paths(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{".", "etc", "../nikki", "nikki/../elsewhere", "/tmp/file"} {
		tree[bad] = manualTreeEntry{Mode: os.ModeDir | 0700}
		if _, err := tree.paths(); err == nil {
			t.Fatal("accepted foreign path")
		}
		delete(tree, bad)
	}
}
