package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/backup"
	"github.com/wellboard/wellboard/internal/migration"
)

func TestMigrate104Backup(t *testing.T) {
	root := t.TempDir()
	src, dst := filepath.Join(root, "old"), filepath.Join(root, "out")
	for _, dir := range []string{src, dst, filepath.Join(src, "templates"), filepath.Join(src, "templates/providers")} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	archive := filepath.Join(dst, "snapshot.wb")
	pass := "synthetic-test-secret"
	files := map[string]string{
		"state.json": `{
  "version": 3, "unknown": true,
  "sources": [{"id":"a","kind":"subscription","url":"https://a.example.invalid/privateA"},{"id":"b","kind":"subscription","url":"https://b.example.invalid/privateB"},{"id":"c","kind":"manual"}],
  "servers":[{"id":"srv1","source_id":"a"}], "groups":[{"id":"grp1"}], "routes":[{"id":"privateRoute"}]
}` + "\n",
		"hwid":                              "synthetic-hwid-104\n" + strings.Repeat("ba", 32) + "\n",
		"templates/custom.yaml":             "id: custom\n",
		"templates/providers/TestList.yaml": "payload: []\n",
	}
	for k, v := range files {
		if err := os.WriteFile(filepath.Join(src, k), []byte(v), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run := func(dest, secret string, want int) []byte {
		t.Helper()
		var out bytes.Buffer
		if rc := Run([]string{"migrate104-backup", src, dest}, strings.NewReader(secret), &out, "/nonexistent"); rc != want {
			t.Fatalf("exit %d, want %d", rc, want)
		}
		for _, marker := range []string{"privateA", "privateB", "synthetic", "privateRoute", root} {
			if strings.Contains(out.String(), marker) {
				t.Fatal("sensitive console output")
			}
		}
		return out.Bytes()
	}
	run(archive, "short", 1)
	run(archive, pass+"\nextra", 1)
	run(filepath.Join(src, "unsafe"), pass, 1)
	if _, err := os.Stat(archive); !os.IsNotExist(err) {
		t.Fatal("unexpected archive")
	}
	var got migration.Inventory104
	if err := json.Unmarshal(run(archive, pass+"\n", 0), &got); err != nil || got != (migration.Inventory104{Subscriptions: 2, Servers: 1, Groups: 1, Routes: 1, Templates: 2}) {
		t.Fatal("unexpected inventory", got, err)
	}
	info, err := os.Stat(archive)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("archive permissions")
	}
	data, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{"privateA", "privateB", "synthetic-hwid-104", "privateRoute", pass} {
		if bytes.Contains(data, []byte(marker)) {
			t.Fatal("plaintext in snapshot")
		}
	}
	decoded, err := backup.Open(data, []byte(pass))
	if err != nil {
		t.Fatal(err)
	}
	if len(decoded.Secrets) != 4 || decoded.Product != "1.0.4" || decoded.Schema != 3 {
		t.Fatal("wrong manifest")
	}
	for name, key := range map[string]string{"state.json": "state.json", "hwid": "identity", "templates/custom.yaml": "template:custom", "templates/providers/TestList.yaml": "template:providers/TestList"} {
		before := files[name]
		after, err := os.ReadFile(filepath.Join(src, name))
		if err != nil || string(after) != before || string(decoded.Secrets[key]) != before {
			t.Fatal("snapshot mismatch", name)
		}
	}
	if _, err := backup.Open(data, []byte("different-passphrase")); err == nil {
		t.Fatal("wrong password accepted")
	}
	corrupted := bytes.Clone(data)
	corrupted[len(corrupted)/2] ^= 1
	if _, err := backup.Open(corrupted, []byte(pass)); err == nil {
		t.Fatal("corruption accepted")
	}
	recovered := filepath.Join(dst, "recovered")
	restore := func(secret string, want int) {
		t.Helper()
		var out bytes.Buffer
		if code := Run([]string{"migrate104-restore", archive, recovered}, strings.NewReader(secret), &out, "/nonexistent"); code != want {
			t.Fatalf("restore exit %d, want %d", code, want)
		}
		if want == 0 {
			var restored migration.Inventory104
			if json.Unmarshal(out.Bytes(), &restored) != nil || restored != got {
				t.Fatal("wrong restored inventory")
			}
		} else if !strings.Contains(out.String(), "snapshot_failed") {
			t.Fatal("wrong failure code")
		}
		for _, v := range []string{root, pass, "privateA", "privateB", "synthetic-hwid-104", "privateRoute"} {
			if strings.Contains(out.String(), v) {
				t.Fatal("sensitive restore output")
			}
		}
	}
	restore("wrong-password", 1)
	if _, err := os.Lstat(recovered); !os.IsNotExist(err) {
		t.Fatal("partial restore")
	}
	restore(pass, 0)
	for name, body := range files {
		path := filepath.Join(recovered, name)
		st, err := os.Lstat(path)
		if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 {
			t.Fatal("invalid restored file", name)
		}
		v, err := os.ReadFile(path)
		if err != nil || string(v) != body {
			t.Fatal("file mismatch", name)
		}
	}
	if err := os.WriteFile(filepath.Join(recovered, "state.json"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	restore(pass, 1)
	if v, err := os.ReadFile(filepath.Join(recovered, "state.json")); err != nil || string(v) != "keep" {
		t.Fatal("overwrote destination")
	}
	if err := os.RemoveAll(recovered); err != nil {
		t.Fatal(err)
	}
	odd := filepath.Join(src, "templates", "unexpected.yml")
	if err := os.WriteFile(odd, []byte("unsupported"), 0600); err != nil {
		t.Fatal(err)
	}
	run(archive+"-unknown", pass, 1)
	if err := os.Remove(odd); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(src, "state.json"), 0644); err != nil {
		t.Fatal(err)
	}
	run(archive+"-unsafe", pass, 1)
	if err := os.Chmod(filepath.Join(src, "state.json"), 0600); err != nil {
		t.Fatal(err)
	}
	run(archive, pass, 1)
	after, err := os.ReadFile(archive)
	if err != nil || !bytes.Equal(data, after) {
		t.Fatal("archive overwritten")
	}
	id := filepath.Join(src, "hwid")
	if err := os.Rename(id, id+".orig"); err != nil {
		t.Fatal(err)
	}
	run(archive+"-missing", pass, 1)
	if err := os.Symlink(id+".orig", id); err != nil {
		t.Fatal(err)
	}
	run(archive+"-link", pass, 1)
	if entries, err := os.ReadDir(dst); err != nil || len(entries) != 1 {
		t.Fatal("unexpected partial output")
	}
}

func TestMigrate104Sources(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(root, "old")
	if err := os.Mkdir(src, 0700); err != nil {
		t.Fatal(err)
	}
	identity := "test-device-104\n" + strings.Repeat("ba", 32) + "\n"
	state := `{"version":3,"sources":[{"id":"sub_a","name":"A","enabled":true,"kind":"subscription","url":"https://a.example.invalid/privateA","userinfo":{"expire":12345}},{"id":"sub_b","name":"B","kind":"subscription","url":"https://b.example.invalid/privateB","update_interval_sec":3600},{"id":"local","kind":"manual"}]}`
	for name, data := range map[string]string{"state.json": state, "hwid": identity} {
		if err := os.WriteFile(filepath.Join(src, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	archive, dest := filepath.Join(root, "old.wb"), filepath.Join(root, "new")
	pass := "synthetic-test-secret"
	if _, err := migration.Backup104(src, archive, []byte(pass)); err != nil {
		t.Fatal(err)
	}
	run := func(dest, secret string, want int) {
		t.Helper()
		var out bytes.Buffer
		rc := Run([]string{"migrate104-sources", archive, dest}, strings.NewReader(secret), &out, "/nonexistent")
		if rc != want {
			t.Fatalf("exit %d, want %d", rc, want)
		}
		for _, marker := range []string{root, "privateA", "privateB", "test-device", pass, "https://"} {
			if strings.Contains(out.String(), marker) {
				t.Fatal("sensitive command output")
			}
		}
		if want == 0 {
			var report migration.Inventory104
			if json.Unmarshal(out.Bytes(), &report) != nil || report != (migration.Inventory104{Subscriptions: 2}) {
				t.Fatal("unexpected inventory")
			}
		}
	}
	run(dest, "invalid-password", 1)
	if _, err := os.Lstat(dest); !os.IsNotExist(err) {
		t.Fatal("failed command published directory")
	}
	run(dest, pass, 0)
	run(dest, pass, 1)
	data, err := os.ReadFile(filepath.Join(dest, "sources.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{"privateA", "privateB", "test-device", "https://"} {
		if bytes.Contains(data, []byte(marker)) {
			t.Fatal("public profile leaked secret")
		}
	}
	p, err := ReadProfile(bytes.NewReader(data))
	if err != nil || p.ID != "initial" || p.DefaultAction.Kind != "BLOCK" || len(p.Subscriptions) != 2 {
		t.Fatal("invalid offline candidate")
	}
	a, b := p.Subscriptions[0], p.Subscriptions[1]
	if a.ID != "sub_a" || !a.Enabled || a.AutoMinutes != 720 || a.ExpiresAt != 12345 || a.Unavailable != "expired" || b.ID != "sub_b" || b.Enabled || b.AutoMinutes != 60 || a.URLRef == b.URLRef {
		t.Fatal("lost flags, schedule, ID, or expiration")
	}
	raw, err := os.ReadFile(filepath.Join(dest, "hwid"))
	if err != nil || string(raw) != identity {
		t.Fatal("identity changed")
	}
	for _, name := range []string{"baseline.json", "state.json", "network.json", "profiles/journal.json"} {
		if _, err := os.Lstat(filepath.Join(dest, name)); !os.IsNotExist(err) {
			t.Fatal("unexpected active state", name)
		}
	}
}

func TestStagePassword104(t *testing.T) {
	for _, tc := range []string{"ok", "short", "two-lines", "empty", "nul", "space", "too-long"} {
		t.Run(tc, func(t *testing.T) {
			pass := "synthetic stage passphrase"
			input := pass + "\r\n"
			switch tc {
			case "short":
				input = "short"
			case "empty":
				input = ""
			case "two-lines":
				input = pass + "\nmore"
			case "nul":
				input = pass + "\x00"
			case "too-long":
				input = strings.Repeat("a", 1025)
			}
			var output bytes.Buffer
			var captured []byte
			rc := RunMigration([]string{"migrate104-recovery-stage", "/legacy", "/candidate"}, strings.NewReader(input), &output, func(src, dest string, p []byte) (migration.Inventory104, error) {
				if src != "/legacy" || dest != "/candidate" || string(p) != pass {
					t.Fatal("invalid stage arguments")
				}
				captured = p
				if tc == "space" {
					return migration.Inventory104{}, migration.ErrUpgradeSpace104
				}
				return migration.Inventory104{Subscriptions: 2}, nil
			})
			if (rc == 0) != (tc == "ok") || (captured != nil) != (tc == "ok" || tc == "space") || !bytes.Equal(captured, make([]byte, len(captured))) || strings.Contains(output.String(), pass) {
				t.Fatal("stdin handling")
			}
			if tc == "space" && !strings.Contains(output.String(), "migration_space_unavailable") {
				t.Fatal("lost space failure")
			}
		})
	}
}
