package profilecmd

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/migration"
)

const keepTestToken = "0123456789abcdef0123456789abcdef"

type keepStartFixture struct {
	root, etc, stage, committing, pending, startup string
	uci                                            func(context.Context) ([sha256.Size]byte, error)
}

func newKeepStartFixture(t *testing.T) *keepStartFixture {
	t.Helper()
	base := t.TempDir()
	f := &keepStartFixture{root: filepath.Join(base, "run"), etc: filepath.Join(base, "etc")}
	f.stage = filepath.Join(f.root, "trial.Ab1234")
	f.committing = filepath.Join(f.stage, "committing")
	f.pending = filepath.Join(f.etc, keepPendingName)
	wb := filepath.Join(f.etc, "wellboard")
	f.startup = filepath.Join(wb, ".startup-pending")
	keepTestOK(t, os.MkdirAll(f.stage, 0700))
	keepTestOK(t, os.MkdirAll(wb, 0700))
	original := []byte("package wellboard\nconfig main 'main'\n\toption enabled '0'\n")
	expected := []byte("package wellboard\nconfig main 'main'\n\toption enabled '1'\n")
	keepTestOK(t, os.WriteFile(filepath.Join(f.stage, "original"), original, 0600))
	keepTestOK(t, os.WriteFile(filepath.Join(f.stage, "expected"), expected, 0600))
	keepTestOK(t, os.WriteFile(f.committing, []byte(keepTestToken), 0600))
	pending := fmt.Sprintf("%x  original\n%x  expected\n", sha256.Sum256(original), sha256.Sum256(expected))
	keepTestOK(t, os.WriteFile(f.pending, []byte(pending), 0600))
	f.uci = func(context.Context) ([sha256.Size]byte, error) { return sha256.Sum256(expected), nil }
	return f
}

func keepTestOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func keepTestConflict(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, errSetupConflict) || errors.Is(err, migration.ErrSnapshotPublished) {
		t.Fatalf("expected conflict before publication, got %v", err)
	}
}

func keepTestPresent(t *testing.T, path string) {
	t.Helper()
	_, err := os.Lstat(path)
	keepTestOK(t, err)
}

func keepTestAbsent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected absent entry, got %v", err)
	}
}

func keepTestReplace(t *testing.T, path string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	keepTestOK(t, err)
	keepTestOK(t, os.WriteFile(path+".new", raw, 0600))
	keepTestOK(t, os.Rename(path+".new", path))
}

func (f *keepStartFixture) dest(t *testing.T) *os.File {
	t.Helper()
	d, err := os.Open(filepath.Dir(f.etc))
	keepTestOK(t, err)
	t.Cleanup(func() { d.Close() })
	return d
}

func (f *keepStartFixture) open(t *testing.T) *manualKeepStart {
	t.Helper()
	s, err := openManualKeepStartAt(context.Background(), keepTestToken, f.root, f.etc, f.uci)
	keepTestOK(t, err)
	t.Cleanup(s.close)
	return s
}

func TestManualKeepStartOrder(t *testing.T) {
	f := newKeepStartFixture(t)
	s := f.open(t)
	keepTestConflict(t, s.commit(f.dest(t)))
	keepTestPresent(t, f.committing)
	keepTestPresent(t, f.pending)
	keepTestOK(t, s.check())
	keepTestOK(t, s.disarm())
	keepTestAbsent(t, f.committing)
	keepTestPresent(t, f.pending)
	keepTestPresent(t, filepath.Join(f.stage, "original"))
	keepTestPresent(t, filepath.Join(f.stage, "expected"))
	keepTestConflict(t, s.check())
	keepTestConflict(t, s.disarm())
	keepTestOK(t, s.commit(f.dest(t)))
	keepTestAbsent(t, f.pending)
	keepTestPresent(t, f.stage)
	keepTestConflict(t, s.commit(f.dest(t)))
	s.close()
	s.close()
	keepTestConflict(t, s.commit(f.dest(t)))
	_, err := openManualKeepStartAt(context.Background(), keepTestToken, f.root, f.etc, f.uci)
	keepTestConflict(t, err)
}

func TestManualKeepStartOpenConflicts(t *testing.T) {
	for _, tc := range []struct {
		name  string
		alter func(*testing.T, *keepStartFixture)
	}{
		{"second trial", func(t *testing.T, f *keepStartFixture) {
			keepTestOK(t, os.Mkdir(filepath.Join(f.root, "trial.Other1"), 0700))
		}},
		{"armed symlink", func(t *testing.T, f *keepStartFixture) {
			keepTestOK(t, os.Symlink("missing", filepath.Join(f.stage, "armed")))
		}},
		{"other pending symlink", func(t *testing.T, f *keepStartFixture) {
			keepTestOK(t, os.Symlink("missing", f.startup))
		}},
		{"pending mode", func(t *testing.T, f *keepStartFixture) {
			keepTestOK(t, os.Chmod(f.pending, 0640))
		}},
		{"pending hardlink", func(t *testing.T, f *keepStartFixture) {
			keepTestOK(t, os.Link(f.pending, f.pending+".link"))
		}},
		{"pending symlink", func(t *testing.T, f *keepStartFixture) {
			keepTestOK(t, os.Rename(f.pending, f.pending+".real"))
			keepTestOK(t, os.Symlink(f.pending+".real", f.pending))
		}},
		{"extra pending line", func(t *testing.T, f *keepStartFixture) {
			raw, err := os.ReadFile(f.pending)
			keepTestOK(t, err)
			keepTestOK(t, os.WriteFile(f.pending, append(raw, '\n'), 0600))
		}},
		{"wrong original", func(t *testing.T, f *keepStartFixture) {
			keepTestOK(t, os.WriteFile(filepath.Join(f.stage, "original"), []byte("different"), 0600))
		}},
		{"wrong expected", func(t *testing.T, f *keepStartFixture) {
			keepTestOK(t, os.WriteFile(filepath.Join(f.stage, "expected"), []byte("different"), 0600))
		}},
		{"wrong token", func(t *testing.T, f *keepStartFixture) {
			keepTestOK(t, os.WriteFile(f.committing, []byte(strings.Repeat("a", 32)), 0600))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newKeepStartFixture(t)
			tc.alter(t, f)
			_, err := openManualKeepStartAt(context.Background(), keepTestToken, f.root, f.etc, f.uci)
			keepTestConflict(t, err)
			keepTestPresent(t, f.committing)
			keepTestPresent(t, f.pending)
		})
	}
}

func TestManualKeepStartReplacement(t *testing.T) {
	for _, tc := range []struct {
		name  string
		alter func(*testing.T, *keepStartFixture)
	}{
		{"committing", func(t *testing.T, f *keepStartFixture) { keepTestReplace(t, f.committing) }},
		{"pending", func(t *testing.T, f *keepStartFixture) { keepTestReplace(t, f.pending) }},
		{"original", func(t *testing.T, f *keepStartFixture) { keepTestReplace(t, filepath.Join(f.stage, "original")) }},
		{"expected", func(t *testing.T, f *keepStartFixture) { keepTestReplace(t, filepath.Join(f.stage, "expected")) }},
		{"stage", func(t *testing.T, f *keepStartFixture) {
			keepTestOK(t, os.Rename(f.stage, f.stage+".old"))
			keepTestOK(t, os.Mkdir(f.stage, 0700))
			for _, name := range []string{"original", "expected", "committing"} {
				raw, err := os.ReadFile(filepath.Join(f.stage+".old", name))
				keepTestOK(t, err)
				keepTestOK(t, os.WriteFile(filepath.Join(f.stage, name), raw, 0600))
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newKeepStartFixture(t)
			s := f.open(t)
			keepTestOK(t, s.check())
			tc.alter(t, f)
			keepTestConflict(t, s.check())
			keepTestConflict(t, s.disarm())
			keepTestConflict(t, s.commit(f.dest(t)))
			keepTestPresent(t, f.committing)
			keepTestPresent(t, f.pending)
		})
	}
}

func TestManualKeepStartRevalidate(t *testing.T) {
	for _, tc := range []struct {
		name  string
		alter func(*testing.T, *keepStartFixture)
	}{
		{"pending replaced", func(t *testing.T, f *keepStartFixture) { keepTestReplace(t, f.pending) }},
		{"normal pending appears", func(t *testing.T, f *keepStartFixture) {
			keepTestOK(t, os.WriteFile(f.startup, nil, 0600))
		}},
		{"committing reappears", func(t *testing.T, f *keepStartFixture) {
			keepTestOK(t, os.WriteFile(f.committing, []byte(keepTestToken), 0600))
		}},
		{"UCI drift", func(t *testing.T, f *keepStartFixture) {
			f.uci = func(context.Context) ([sha256.Size]byte, error) { return sha256.Sum256([]byte("different")), nil }
		}},
		{"UCI failure", func(t *testing.T, f *keepStartFixture) {
			f.uci = func(context.Context) ([sha256.Size]byte, error) {
				return [sha256.Size]byte{}, errors.New("test UCI failure")
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newKeepStartFixture(t)
			s, err := openManualKeepStartAt(context.Background(), keepTestToken, f.root, f.etc, func(ctx context.Context) ([sha256.Size]byte, error) {
				return f.uci(ctx)
			})
			keepTestOK(t, err)
			t.Cleanup(s.close)
			keepTestOK(t, s.disarm())
			keepTestAbsent(t, f.committing)
			tc.alter(t, f)
			keepTestConflict(t, s.commit(f.dest(t)))
			keepTestPresent(t, f.pending)
		})
	}
}

func TestManualKeepStartReplacementDuringUCI(t *testing.T) {
	f := newKeepStartFixture(t)
	s := f.open(t)
	keepTestOK(t, s.disarm())
	read := s.readUCI
	s.readUCI = func(ctx context.Context) ([sha256.Size]byte, error) {
		keepTestReplace(t, f.pending)
		return read(ctx)
	}
	keepTestConflict(t, s.commit(f.dest(t)))
	keepTestPresent(t, f.pending)
	keepTestAbsent(t, f.committing)
}

func TestManualKeepStartSyncFailure(t *testing.T) {
	f := newKeepStartFixture(t)
	s := f.open(t)
	keepTestOK(t, s.disarm())
	s.syncPending = func() error {
		keepTestAbsent(t, f.pending)
		return errors.New("test directory sync failure")
	}
	if err := s.commit(f.dest(t)); !errors.Is(err, migration.ErrSnapshotPublished) {
		t.Fatalf("expected visible publication error, got %v", err)
	}
	keepTestAbsent(t, f.pending)
	keepTestAbsent(t, f.committing)
	keepTestConflict(t, s.commit(f.dest(t)))
}
