package store

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newProxyVault(t *testing.T) Vault {
	t.Helper()
	return Vault{Root: filepath.Join(t.TempDir(), "profiles")}
}

func proxiesDir(v Vault) string {
	return filepath.Join(filepath.Dir(v.Root), "sources", "proxies")
}

func TestPutProxySourceStoresPrivateFile(t *testing.T) {
	v := newProxyVault(t)
	payload := `{"type":"vless","uuid":"secret-uuid","server":"10.0.0.1","port":443}`
	ref, err := v.PutProxySource([]byte(payload))
	if err != nil {
		t.Fatal(err)
	}
	if len(ref) != 32 || !validProxyRef(ref) || strings.ToLower(ref) != ref {
		t.Fatalf("bad ref %q", ref)
	}
	got, err := os.ReadFile(filepath.Join(proxiesDir(v), ref))
	if err != nil || string(got) != payload {
		t.Fatal("stored payload mismatch", err)
	}
	info, err := os.Stat(filepath.Join(proxiesDir(v), ref))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("file must be 0600", info)
	}
	for _, p := range []string{filepath.Join(filepath.Dir(v.Root), "sources"), proxiesDir(v)} {
		st, err := os.Stat(p)
		if err != nil || st.Mode().Perm() != 0700 {
			t.Fatalf("%s must be 0700: %v", p, err)
		}
	}
}

func TestPutProxySourceFreshRefEveryCall(t *testing.T) {
	v := newProxyVault(t)
	a, err := v.PutProxySource([]byte(`{"a":1}`))
	if err != nil {
		t.Fatal(err)
	}
	b, err := v.PutProxySource([]byte(`{"a":1}`))
	if err != nil || a == b {
		t.Fatal("refs must be fresh per call", a, b)
	}
	items, err := os.ReadDir(proxiesDir(v))
	if err != nil || len(items) != 2 {
		t.Fatal("both files must be stored")
	}
}

func TestPutProxySourceRejectsNonObjects(t *testing.T) {
	v := newProxyVault(t)
	for _, bad := range []string{
		``, `[1,2]`, `"vless"`, `null`, `42`, `{"a":1} trailing`, `{,}`,
		`{"a":1,"a":2}`, `{"A":1}`, `{"a":` + strings.Repeat("[", 20) + strings.Repeat("]", 20) + `}`,
	} {
		ref, err := v.PutProxySource([]byte(bad))
		if err == nil || !errors.Is(err, ErrProxySource) || ref != "" {
			t.Fatalf("expected ErrProxySource for %q", bad)
		}
	}
	if items, err := os.ReadDir(proxiesDir(v)); err == nil && len(items) != 0 {
		t.Fatal("rejected puts must not leave files")
	}
}

func TestPutProxySourceSizeLimit(t *testing.T) {
	v := newProxyVault(t)
	fit := []byte(`{"pad":"` + strings.Repeat("x", 1<<20-10) + `"}`)
	if len(fit) != proxySourceLimit {
		t.Fatalf("fixture size %d", len(fit))
	}
	if _, err := v.PutProxySource(fit); err != nil {
		t.Fatal("exactly 1 MiB must be accepted", err)
	}
	v2 := newProxyVault(t)
	big := []byte(`{"pad":"` + strings.Repeat("x", 1<<20-9) + `"}`)
	if _, err := v2.PutProxySource(big); !errors.Is(err, ErrProxySource) {
		t.Fatal("over 1 MiB must fail")
	}
}

func TestPutProxySourceQuota(t *testing.T) {
	v := newProxyVault(t)
	payload := []byte(`{"pad":"` + strings.Repeat("x", 900000) + `"}`)
	if len(payload) >= proxySourceLimit {
		t.Fatal("fixture must fit the per-file limit")
	}
	for i := 0; i < 9; i++ {
		if _, err := v.PutProxySource(payload); err != nil {
			t.Fatal("puts within quota must pass:", err)
		}
	}
	if _, err := v.PutProxySource(payload); !errors.Is(err, ErrQuota) {
		t.Fatal("store quota must bind")
	}
}

func TestDropProxySourceIdempotent(t *testing.T) {
	v := newProxyVault(t)
	ref, err := v.PutProxySource([]byte(`{"uuid":"secret"}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := v.DropProxySource(ref); err != nil {
		t.Fatal(err)
	}
	if err := v.DropProxySource(ref); err != nil {
		t.Fatal("repeat drop must succeed")
	}
	items, _ := os.ReadDir(proxiesDir(v))
	if len(items) != 0 {
		t.Fatal("file must be gone")
	}
}

func TestDropProxySourceRejectsBadRefs(t *testing.T) {
	v := newProxyVault(t)
	for _, bad := range []string{
		"", "../escape", "a/b", strings.Repeat("A", 32), strings.Repeat("a", 31) + "g",
		strings.Repeat("a", 33), "abc", "../../etc/passwd", "..", ".",
	} {
		if err := v.DropProxySource(bad); !errors.Is(err, ErrProxySource) {
			t.Fatalf("bad ref %q must be rejected", bad)
		}
	}
}

func TestDropProxySourceDoesNotFollowSymlinks(t *testing.T) {
	v := newProxyVault(t)
	outside := filepath.Join(t.TempDir(), "victim.txt")
	if err := os.WriteFile(outside, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	dir, err := v.proxyDir()
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, strings.Repeat("a", 32))
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if err := v.DropProxySource(strings.Repeat("a", 32)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatal("symlink target must survive")
	}
	if _, err := os.Lstat(link); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("the link itself must be removed")
	}
}

func TestPutProxySourceRefusesForeignAndTamperedFiles(t *testing.T) {
	v := newProxyVault(t)
	dir, err := v.proxyDir()
	if err != nil {
		t.Fatal(err)
	}
	foreign := filepath.Join(dir, strings.Repeat("b", 32))
	if err := os.WriteFile(foreign, []byte(`{"other":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	// Foreign files are never overwritten: the fresh random ref cannot
	// collide with the planted name, and a planted name is left alone.
	if _, err := v.PutProxySource([]byte(`{"mine":1}`)); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(foreign)
	if err != nil || string(got) != `{"other":true}` {
		t.Fatal("foreign file was modified")
	}
	// Tampered leaf: a symlink occupying the proxies directory.
	v2 := newProxyVault(t)
	real := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.Mkdir(real, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(filepath.Dir(v2.Root), "sources"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(filepath.Dir(v2.Root), "sources", "proxies")); err != nil {
		t.Fatal(err)
	}
	if _, err := v2.PutProxySource([]byte(`{"a":1}`)); !errors.Is(err, ErrProxySource) {
		t.Fatal("symlinked proxies dir must fail closed", err)
	}
	// Tampered component: a file where the sources directory should be.
	v3 := newProxyVault(t)
	if err := os.MkdirAll(filepath.Dir(v3.Root), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(v3.Root), "sources"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := v3.PutProxySource([]byte(`{"a":1}`)); err == nil {
		t.Fatal("file in place of sources dir must fail")
	}
}

func TestPutProxySourceNoPayloadInErrors(t *testing.T) {
	v := newProxyVault(t)
	secret := "TOPSECRET-UUID-VALUE"
	_, err := v.PutProxySource([]byte(`{"uuid":"` + secret + `","a":` + strings.Repeat("1", 1<<21) + `}`))
	if err == nil {
		t.Fatal("oversize must fail")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatal("closed parameters leaked into error")
	}
	_, err = v.PutProxySource([]byte(`{"uuid":"` + secret + `","b":}`))
	if err == nil || strings.Contains(err.Error(), secret) {
		t.Fatal("closed parameters leaked into error")
	}
}

func TestSameProxySource(t *testing.T) {
	v := newProxyVault(t)
	data := []byte(`{"sample":"one"}`)
	ref, err := v.PutProxySource(data)
	if err != nil {
		t.Fatal(err)
	}
	check := func(ref string, b []byte, match, fail bool) {
		t.Helper()
		same, err := v.SameProxySource(ref, b)
		if same != match || (err != nil) != fail {
			t.Fatal("wrong comparison outcome", same, err)
		}
	}
	check(ref, data, true, false)
	check(ref, []byte(`{"sample":"two"}`), false, false)
	check(ref, []byte(`{}`), false, false)
	check("../other", data, false, false)
	check(strings.Repeat("a", 32), data, false, false)
	path := filepath.Join(proxiesDir(v), ref)
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	check(ref, data, false, true)
	if err := os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path+".old", path); err != nil {
		t.Fatal(err)
	}
	check(ref, data, false, true)
}
