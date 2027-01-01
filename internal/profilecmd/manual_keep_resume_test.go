package profilecmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/migration"
)

func TestResumeInstallCLI(t *testing.T) {
	id := strings.Repeat("d", 32)
	args := []string{id, "/root/wb-program", strings.Repeat("b", 64), strings.Repeat("c", 64), "/root/wb-old", "/root/wb-new", "192.168.10.1", "--check-only"}
	invalid := [][]string{nil, args[:7], append(slices.Clone(args), manualResumeConsent+id)}
	for i, options := range map[int][]string{
		0: {strings.ToUpper(id), "../" + id, id[:31]}, 1: {args[4], "/tmp/wb-test", "/root/wb-recovery"},
		2: {args[2][1:]}, 3: {strings.ToUpper(args[3])}, 4: {args[5]}, 5: {"/root/wb-x/../wb-new"},
		6: {"127.0.0.1", "::ffff:192.168.10.1", "8.8.8.8"},
		7: {"", "--force", "--check-only=" + id, manualKeepConsent + id, manualReturnConsent + id, manualTrialConsent + id, manualResumeConsent + strings.Repeat("e", 32)},
	} {
		for _, option := range options {
			bad := slices.Clone(args)
			bad[i] = option
			invalid = append(invalid, bad)
		}
	}
	for _, bad := range invalid {
		var out bytes.Buffer
		rc := manualResumeInstallCLI(bad, &out, func(migration.ManualInstallInput, netip.Addr, bool) error {
			t.Fatal("accepted invalid args or unrelated consent")
			return nil
		})
		var got manualResumeResult
		if rc != 1 || json.Unmarshal(out.Bytes(), &got) != nil || got != (manualResumeResult{Error: "invalid"}) || bytes.Contains(out.Bytes(), []byte(id)) {
			t.Fatal("invalid rejection")
		}
	}
	for _, commit := range []bool{false, true} {
		current := slices.Clone(args)
		if commit {
			current[7] = manualResumeConsent + id
		}
		for _, tc := range []struct {
			err  error
			code string
		}{
			{nil, ""}, {errManualBusy, "busy"}, {migration.ErrRollbackExists, "busy"},
			{errManualInternet, "connectivity_unverified"}, {errManualExitUnavailable, "vpn_exit_unverified"},
			{errManualNetwork, "network_changed"}, {migration.ErrManualTreeChanged, "profile_changed"},
			{migration.ErrAPKInventory, "inventory_unverified"}, {errors.Join(migration.ErrSnapshotPublished, errManualBusy), "install_state_uncertain"},
			{errors.New("private-path"), "resume_unverified"},
		} {
			var out bytes.Buffer
			calls := 0
			rc := manualResumeInstallCLI(current, &out, func(input migration.ManualInstallInput, gw netip.Addr, write bool) error {
				calls++
				want := migration.ManualInstallInput{ID: id, Backup: args[1], ProgramSHA: args[2], ControllerSHA: args[3], Kit: args[4], Candidate: args[5]}
				if input != want || gw.String() != args[6] || write != commit {
					t.Fatal("wrong request")
				}
				return tc.err
			})
			var got manualResumeResult
			want := manualResumeResult{InventoryOnly: !commit, Error: tc.code}
			if tc.err == nil {
				want.ID, want.Installed, want.InstallAuthorized = id, commit, commit
				want.RouterVerified, want.LANVerified, want.ExitsVerified, want.RPCVerified = true, true, true, true
			}
			if calls != 1 || (rc == 0) != (tc.err == nil) || json.Unmarshal(out.Bytes(), &got) != nil || got != want || !strings.Contains(out.String(), `"install_authorized":`) {
				t.Fatal("wrong CLI result", rc, got)
			}
			for _, secret := range []string{"private-path", "/root/", args[2], args[6]} {
				if strings.Contains(out.String(), secret) {
					t.Fatal("disclosed private input")
				}
			}
		}
	}
	var out bytes.Buffer
	rc, handled := ManualRecoveryCommand([]string{manualResumeInstallCommand}, &out)
	if handled != (migration.CandidateProbe104 != "") || handled && rc != 1 || !handled && out.Len() != 0 {
		t.Fatal("wrong dispatch for build type")
	}
}

func TestResumeInstallLockExclusion(t *testing.T) {
	run, locks, keys := manualRecoveryDirs(t)
	jobs := filepath.Join(t.TempDir(), "setup")
	ok := func() error { return nil }
	work := func(check func() error) error {
		checkManualRecoveryLocks(t, keys, true)
		if f, err := setupLock(jobs); err == nil {
			f.Close()
			t.Fatal("concurrent setup allowed")
		}
		if err := resumeKeepLocks(run, locks, jobs, ok, func(func() error) error { return nil }); !errors.Is(err, errManualBusy) {
			t.Fatal("concurrent watcher allowed", err)
		}
		return check()
	}
	if err := resumeKeepLocks(run, locks, jobs, ok, work); err != nil {
		t.Fatal(err)
	}
	checkManualRecoveryLocks(t, keys, false)
	f, err := setupLock(jobs)
	if err != nil {
		t.Fatal(err)
	}
	if err := resumeKeepLocks(run, locks, jobs, ok, work); !errors.Is(err, errManualBusy) {
		t.Fatal("ignored active setup job")
	}
	f.Close()
	for _, path := range []string{filepath.Join(locks, "wellboard-manual-stop-watch.lock"), filepath.Join(jobs, "lock")} {
		err := resumeKeepLocks(run, locks, jobs, ok, func(check func() error) error {
			if err := os.Rename(path, path+".old"); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, nil, 0600); err != nil {
				t.Fatal(err)
			}
			return check()
		})
		if !errors.Is(err, errManualBusy) {
			t.Fatal("lost lock accepted", err)
		}
		checkManualRecoveryLocks(t, keys, false)
	}
}

func TestResumeInstallProbeOrder(t *testing.T) {
	const want = "SPSXSRS"
	denied := errors.New("lost guard")
	for cut := 1; cut <= len(want)+1; cut++ {
		order := ""
		stage := func(code string) func() error {
			return func() error {
				order += code
				if len(order) == cut {
					return denied
				}
				return nil
			}
		}
		err := checkResumeProbes(stage("S"), stage("P"), stage("X"), stage("R"))
		if order != want[:min(cut, len(want))] || (err == nil) != (cut > len(want)) || err != nil && err != denied {
			t.Fatal("continued after lost guard or path", cut, order, err)
		}
	}
}
