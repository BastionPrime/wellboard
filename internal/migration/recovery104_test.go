package migration

import (
	"github.com/wellboard/wellboard/internal/store"
	"golang.org/x/sys/unix"
	"os"
	"path/filepath"
	"testing"
)

func TestRecovery104Space(t *testing.T) {
	fs := unix.Statfs_t{Bsize: 4096, Bavail: 4096}
	if !recoverySpace104(fs, 7<<20) || recoverySpace104(fs, 8<<20) || recoverySpace104(fs, -1) {
		t.Fatal("wrong space margin")
	}
	for _, bad := range []unix.Statfs_t{{Type: unix.TMPFS_MAGIC}, {Type: unix.RAMFS_MAGIC}, {Flags: unix.ST_NOEXEC}, {Flags: unix.ST_RDONLY}} {
		bad.Bsize = 4096
		bad.Bavail = 4096
		if recoverySpace104(bad, 1) {
			t.Fatal("unsafe destination")
		}
	}
}
func TestRecovery104Copy(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "source"), filepath.Join(dir, "target")
	data := []byte("synthetic recovery program")
	if err := os.WriteFile(src, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := copyRecovery104(src, dst, 1, 0700); err == nil {
		t.Fatal("oversize")
	}
	digest, err := copyRecovery104(src, dst, 1024, 0700)
	if err != nil || digest != store.Digest(data) {
		t.Fatal(err)
	}
	if _, err := copyRecovery104(src, dst, 1024, 0700); err == nil {
		t.Fatal("clobber")
	}
	if err := os.Remove(src); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dst)
	if err != nil || string(got) != string(data) {
		t.Fatal("lost copy")
	}
	if err := os.Symlink(dst, src); err != nil {
		t.Fatal(err)
	}
	if _, err := copyRecovery104(src, dst+"-new", 1024, 0700); err == nil {
		t.Fatal("symlink")
	}
}

func TestRecoveryPolicy104(t *testing.T) {
	digest := store.Digest([]byte("synthetic policy"))
	for _, tc := range []struct {
		running bool
		policy  string
		accept  bool
	}{
		{false, "", true}, {false, digest, false}, {true, "", false}, {true, "invalid", false}, {true, "core-only", true}, {true, digest, true},
	} {
		p := ServicePIDs104{NikkiPolicy: tc.policy}
		if tc.policy == digest {
			p.NikkiLAN = "br-lan"
		}
		if tc.running {
			p.Nikki = 42
			p.NikkiSupervisor = 41
		}
		s, err := p.status()
		if (err == nil) != tc.accept || err == nil && (!s.valid() || s.NikkiPolicy != tc.policy) {
			t.Fatal(tc, err)
		}
	}
}
