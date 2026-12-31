package profilecmd

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"regexp"

	"github.com/wellboard/wellboard/internal/migration"
	"golang.org/x/sys/unix"
)

func startManualTrial(ctx context.Context, locks serviceLocks104, guard func() error, identity func(bool) (string, error), handoff func(string) error) error {
	if handoff == nil {
		return errSetupConflict
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return err
	}
	token := hex.EncodeToString(raw[:])
	return trialStart{handoff: func() error { return handoff(token) }, guard: guard, identity: identity, stopped: manualPackageStopped,
		runtime: func() (active104, error) { return readTrialRuntime(ctx) },
		active:  func() error { return migration.CheckTrialUCI(false) },
		launch: func(authorize func() error) error {
			c, cancel := context.WithTimeout(ctx, trialLaunchLimit)
			defer cancel()
			cmd := trialCommand(c, "/etc/init.d/wellboard", "vpn_on")
			cmd.Env = append(cmd.Env, "WELLBOARD_HANDOFF="+token)
			return locks.runTrialCommand(c, cmd, authorize)
		}}.run()
}

type trialStart struct {
	guard, stopped, active, handoff func() error
	identity                        func(bool) (string, error)
	runtime                         func() (active104, error)
	launch                          func(func() error) error
}

func (s trialStart) run() error {
	if err := s.guard(); err != nil {
		return atSwitchStep("start_guard", err)
	}
	var expected string
	authorize := func() error {
		if err := s.stopped(); err != nil {
			return atSwitchStep("start_authorize", err)
		}
		sha, err := s.identity(false)
		if err != nil {
			return atSwitchStep("start_authorize", err)
		}
		if len(sha) != 64 || expected != "" {
			return atSwitchStep("start_authorize", errSetupConflict)
		}
		expected = sha
		return atSwitchStep("start_guard", s.guard())
	}
	if err := s.launch(authorize); err != nil {
		return atSwitchStep("start_command", err)
	}
	if expected == "" {
		return atSwitchStep("start_authorize", errSetupConflict)
	}
	if err := s.guard(); err != nil {
		return atSwitchStep("start_guard", err)
	}
	actual, err := s.runtime()
	if err != nil {
		return atSwitchStep("start_runtime", err)
	}
	if actual.revision != 1 || actual.digest != expected {
		return atSwitchStep("start_manifest", errSetupConflict)
	}
	sha, err := s.identity(true)
	if err != nil {
		return atSwitchStep("start_profile", err)
	}
	if sha != expected {
		return atSwitchStep("start_profile", errSetupConflict)
	}
	if err := s.active(); err != nil {
		return atSwitchStep("start_uci", err)
	}
	if err := s.guard(); err != nil {
		return atSwitchStep("start_guard", err)
	}
	return atSwitchStep("start_handoff", s.handoff())
}

var trialStageName = regexp.MustCompile(`^trial\.[a-zA-Z0-9]{6}$`)

func acceptTrial(root, token string) error {
	if !validWatchID(token) {
		return errSetupConflict
	}
	parent, err := os.OpenFile(root, unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_RDONLY, 0)
	if err != nil {
		return err
	}
	defer parent.Close()
	names, err := parent.Readdirnames(-1)
	if err != nil {
		return err
	}
	stage := ""
	for _, name := range names {
		if ok, _ := filepath.Match("trial.??????", name); !ok {
			continue
		}
		if stage != "" || !trialStageName.MatchString(name) {
			return errSetupConflict
		}
		stage = name
	}
	if stage == "" {
		return errSetupConflict
	}
	fd, err := unix.Openat(int(parent.Fd()), stage, unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	var dir, stat unix.Stat_t
	if unix.Fstat(fd, &dir) != nil || dir.Uid != uint32(os.Geteuid()) || dir.Mode&07777 != 0700 || unix.Fstatat(fd, "armed", &stat, unix.AT_SYMLINK_NOFOLLOW) != unix.ENOENT {
		return errSetupConflict
	}
	f, err := unix.Openat(fd, "committing", unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(f), "committing")
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.Mode() != 0600 || info.Size() != 32 {
		return errSetupConflict
	}
	data, err := io.ReadAll(io.LimitReader(file, 33))
	if err != nil || string(data) != token {
		return errSetupConflict
	}
	var now unix.Stat_t
	if unix.Fstat(f, &stat) != nil || stat.Uid != dir.Uid || stat.Nlink != 1 || unix.Fstatat(fd, "committing", &now, unix.AT_SYMLINK_NOFOLLOW) != nil || now.Dev != stat.Dev || now.Ino != stat.Ino || now.Ctim != stat.Ctim {
		return errSetupConflict
	}
	// A trial ACK is not permanent approval. Keep recover_trial armed
	// until vpn_off clears the marker, even if the watcher exits mid-ACK.
	return nil
}
