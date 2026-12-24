package migration

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

const manualCrashEnv = "WB_TEST_MANUAL_RETURN_CRASH_CHILD"
const manualCrashReady = "MANUAL_RETURN_CRASH_AFTER_NIKKI\n"

func manualCrashBaseline() manualState {
	return manualState{arch: []byte(bpiArch104 + "\n"), db: []byte(manualDB104(manualFixture104)), world: []byte("nikki\nluci-app-nikki\nluci-i18n-nikki-ru\nmihomo-alpha\n")}
}

func TestManualReturnCrash(t *testing.T) {
	etc, _ := manualTreeFixture(t)
	parent := filepath.Dir(etc)
	fixed := filepath.Join(parent, "etc")
	manualUCIMust(t, os.Rename(etc, fixed))
	etc = fixed
	manualUCIMust(t, os.Chmod(parent, 0700))
	archive, key, scratch := filepath.Join(parent, "archives"), filepath.Join(parent, "keys"), filepath.Join(parent, "scratch")
	for _, dir := range []string{archive, key, scratch} {
		manualUCIMust(t, os.Mkdir(dir, 0700))
	}
	baseline := manualCrashBaseline()
	for name, data := range map[string][]byte{"etc/apk/arch": baseline.arch, "etc/apk/world": baseline.world, "lib/apk/db/installed": baseline.db} {
		path := filepath.Join(parent, name)
		manualUCIMust(t, os.MkdirAll(filepath.Dir(path), 0700))
		manualUCIMust(t, os.WriteFile(path, data, 0600))
	}
	if os.Getenv("WB_TEST_TIGHT_VOLUME") == "1" {
		manualUCIMust(t, os.WriteFile(filepath.Join(etc, "wellboard", "large.db"), make([]byte, 8<<20), 0600))
	}
	want, err := scanManualTree(etc)
	manualUCIMust(t, err)
	nikki, wellboard, uci := filepath.Join(etc, "nikki"), filepath.Join(etc, "wellboard"), filepath.Join(etc, "config", "nikki")
	uciBefore, err := manualReturnState(uci)
	manualUCIMust(t, err)
	_, err = runManualUCI(etc, archive, key, true)
	manualUCIMust(t, err)
	_, err = runManualPair(etc, archive, key, true)
	manualUCIMust(t, err)
	manualUCIMust(t, os.RemoveAll(nikki))
	manualUCIMust(t, os.RemoveAll(wellboard))
	manualUCIMust(t, os.Remove(uci))

	stopped := func() error { return nil }
	wrong := baseline
	wrong.world = append([]byte("other\n"), baseline.world...)
	if !errors.Is(returnManualSettings(parent, archive, key, scratch, wrong, stopped), ErrAPKInventory) {
		t.Fatal("ignored package change")
	}
	wrong = baseline
	wrong.nikki = true
	if !errors.Is(returnManualSettings(parent, archive, key, scratch, wrong, stopped), ErrAPKInventory) {
		t.Fatal("ignored pending config mismatch")
	}
	manualUCIMust(t, os.WriteFile(uci, []byte("foreign"), 0600))
	if !errors.Is(returnManualSettings(parent, archive, key, scratch, baseline, stopped), ErrAPKConfigConflict) {
		t.Fatal("ignored UCI preflight conflict")
	}
	manualUCINotCreated(t, nikki)
	manualUCINotCreated(t, wellboard)
	if v, err := os.ReadFile(uci); err != nil || string(v) != "foreign" {
		t.Fatal("lost foreign UCI")
	}
	manualUCIMust(t, os.Remove(uci))
	exe, err := os.Executable()
	manualUCIMust(t, err)
	read, write, err := os.Pipe()
	manualUCIMust(t, err)
	defer read.Close()
	_, err = io.WriteString(write, manualCrashReady)
	closeErr := write.Close()
	manualUCIMust(t, errors.Join(err, closeErr))
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestManualReturnCrashSubprocess$")
	cmd.Dir = parent
	cmd.Env = []string{manualCrashEnv + "=1", "TMPDIR=" + parent}
	cmd.ExtraFiles = []*os.File{read}
	out, err := cmd.Output()
	var exit *exec.ExitError
	if ctx.Err() != nil || !errors.As(err, &exit) {
		t.Fatal("expected the test child to terminate at the crash point")
	}
	status, ok := exit.Sys().(syscall.WaitStatus)
	if !ok || !status.Signaled() || status.Signal() != syscall.SIGKILL || !bytes.Equal(out, []byte(manualCrashReady)) {
		t.Fatal("test child did not reach the guarded SIGKILL point")
	}
	before := make(map[string]os.FileInfo)
	manualUCIMust(t, filepath.Walk(nikki, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		before[path] = info
		return nil
	}))
	manualUCINotCreated(t, wellboard)
	manualUCINotCreated(t, uci)
	logScratch := func(phase string) {
		var entries int
		var size int64
		manualUCIMust(t, filepath.WalkDir(scratch, func(path string, entry fs.DirEntry, err error) error {
			if err != nil || path == scratch {
				return err
			}
			entries++
			if entry.Type().IsRegular() {
				info, err := entry.Info()
				if err != nil {
					return err
				}
				size += info.Size()
			}
			return nil
		}))
		t.Logf("scratch %s: %d entries, %d regular-file bytes", phase, entries, size)
	}
	logScratch("after SIGKILL")
	var staged os.FileInfo
	manualUCIMust(t, filepath.WalkDir(scratch, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Name() != "state.json" || filepath.Base(filepath.Dir(path)) != "wellboard" {
			return nil
		}
		if staged != nil || !entry.Type().IsRegular() {
			return errors.New("ambiguous staged WellBoard state")
		}
		staged, err = entry.Info()
		return err
	}))
	if staged == nil {
		t.Fatal("interrupted staging does not contain WellBoard state")
	}
	if os.Getenv("WB_TEST_TIGHT_VOLUME") == "1" {
		manualUCIMust(t, os.WriteFile(filepath.Join(parent, "reserved"), make([]byte, 12<<20), 0600))
	}

	manualUCIMust(t, returnManualSettings(parent, archive, key, scratch, baseline, stopped))
	got, err := scanManualTree(etc)
	if err != nil || !maps.Equal(got, want) {
		t.Fatal("restored data differs in paths, bytes, or modes")
	}
	uciAfter, err := manualReturnState(uci)
	if err != nil || uciAfter != uciBefore || uciAfter.Digest == "" {
		t.Fatal("restored UCI bytes or mode differ")
	}
	for path, original := range before {
		now, err := os.Lstat(path)
		if err != nil || !os.SameFile(original, now) || !now.ModTime().Equal(original.ModTime()) {
			t.Fatal("resuming changed the already published Nikki tree")
		}
	}
	logScratch("after resuming")
	entries, err := os.ReadDir(scratch)
	manualUCIMust(t, err)
	if len(entries) != 0 {
		t.Fatal("scratch is not empty after successful resume")
	}
	published, err := os.Lstat(filepath.Join(wellboard, "state.json"))
	if err != nil || !os.SameFile(staged, published) {
		t.Fatal("resume did not publish the original staged WellBoard state")
	}
}

func TestManualReturnCrashSubprocess(t *testing.T) {
	if os.Getenv(manualCrashEnv) != "1" {
		t.Skip("subprocess only")
	}
	pipe := os.NewFile(3, "test-parent-pipe")
	if pipe == nil {
		t.Fatal("missing test parent pipe")
	}
	defer pipe.Close()
	if st, err := pipe.Stat(); err != nil || st.Mode()&os.ModeNamedPipe == 0 {
		t.Fatal("missing inherited test pipe")
	}
	token, err := io.ReadAll(io.LimitReader(pipe, int64(len(manualCrashReady)+1)))
	if err != nil || !bytes.Equal(token, []byte(manualCrashReady)) {
		t.Fatal("invalid test parent handshake")
	}
	parent, err := os.Getwd()
	if err != nil || !strings.HasPrefix(filepath.Base(parent), "TestManualReturnCrash") || !privateDir(parent) {
		t.Fatal("not in the private test fixture parent")
	}
	etc, archive, key, scratch := filepath.Join(parent, "etc"), filepath.Join(parent, "archives"), filepath.Join(parent, "keys"), filepath.Join(parent, "scratch")
	for _, dir := range []string{etc, archive, key, scratch} {
		if !privateDir(dir) {
			t.Fatal("unsafe test fixture directory")
		}
	}
	nikki, wellboard := filepath.Join(etc, "nikki"), filepath.Join(etc, "wellboard")
	manualUCINotCreated(t, nikki)
	manualUCINotCreated(t, wellboard)
	guard := func() error {
		st, err := os.Lstat(nikki)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil || !st.IsDir() {
			return errors.New("invalid published Nikki tree")
		}
		if _, err := os.Lstat(wellboard); !os.IsNotExist(err) {
			return errors.New("WellBoard was already published")
		}
		if _, err := io.WriteString(os.Stdout, manualCrashReady); err != nil {
			return err
		}
		return syscall.Kill(os.Getpid(), syscall.SIGKILL)
	}
	_ = returnManualSettings(parent, archive, key, scratch, manualCrashBaseline(), guard)
	t.Fatal("subprocess returned without SIGKILL")
}
