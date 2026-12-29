package migration

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func stopPreparedManual(req manualBindRequest, candidate string, compile ManualProfileCheck, read func() (ServicePIDs104, error), guard func() error, ready func(string) error, stop func(ServicePIDs104, func() error) error) (manualJournal, error) {
	return stopPreparedManualWithBeforeStop(req, candidate, compile, read, guard, ready, stop, func(ServicePIDs104, func() error) error { return nil })
}

func TestManualBeforeStop(t *testing.T) {
	lostGuard := errors.New("synthetic loss of guard")
	lostRead := errors.New("synthetic snapshot read failure")
	refused := errors.New("synthetic client path failure")
	stageReached := errors.New("synthetic end of test at staging boundary")
	snapshot := ServicePIDs104{WellBoard: 45, Nikki: 43, NikkiSupervisor: 42, NikkiPolicy: strings.Repeat("a", 64), NikkiLAN: "br-lan"}
	plan, err := snapshot.ManualPlan()
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name          string
		want          []error
		reads, probes int
		stages        int
	}{
		{"missing_check", []error{ErrSnapshot}, 0, 0, 0},
		{"foreign_plan", []error{ErrSnapshot}, 1, 0, 0},
		{"history_space", []error{ErrUpgradeSpace104}, 1, 0, 0},
		{"history_archive", []error{ErrManualStopArchive}, 1, 0, 0},
		{"guard_before", []error{lostGuard}, 1, 0, 0},
		{"guard_after", []error{lostGuard}, 2, 1, 0},
		{"snapshot_after", []error{ErrSnapshot}, 3, 1, 0},
		{"read_error_after", []error{lostRead}, 3, 1, 0},
		{"callback_refusal", []error{refused}, 3, 1, 0},
		{"callback_and_guard_refusal", []error{refused, lostGuard}, 2, 1, 0},
		{"success", []error{stageReached}, 4, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			req := manualBindRequest{root: root, control: filepath.Join(root, "control"), id: strings.Repeat("a", 32)}
			candidate := filepath.Join(root, "candidate")
			assertUnstaged := func() {
				t.Helper()
				for _, path := range []string{
					filepath.Join(root, "wb-receipt-"+req.id),
					filepath.Join(root, "wb-keys-"+req.id, "journal.wbk"),
					filepath.Join(req.control, "stopping.json"),
					filepath.Join(req.control, "active.json"),
				} {
					manualUCINotCreated(t, path)
				}
			}
			state := snapshot
			var guardErr, readErr error
			var reads, probes, stages int
			preflightDone := false
			read := func() (ServicePIDs104, error) { reads++; return state, readErr }
			guard := func() error { return guardErr }
			ready := func(id string) error {
				if id != req.id {
					t.Fatalf("ready called with wrong backup ID: %q", id)
				}
				return nil
			}
			stop := func(ServicePIDs104, func() error) error {
				t.Fatal("stop called before staging succeeded")
				return nil
			}
			preflight := func(got manualBindRequest, kit string, _ func() (ServicePIDs104, error), check func() error, retry bool, _ ManualProfileCheck) (manualBindRequest, error) {
				if preflightDone || reads != 1 || got != req || kit != candidate || !retry {
					t.Fatal("unexpected preflight call")
				}
				if err := check(); err != nil {
					t.Fatal(err)
				}
				got.services = plan
				switch tc.name {
				case "history_space", "history_archive":
					preflightDone = true
					return manualBindRequest{}, tc.want[0]
				case "foreign_plan":
					got.services.WellBoard = !plan.WellBoard
				case "guard_before":
					guardErr = lostGuard
				}
				preflightDone = true
				return got, nil
			}
			beforeStop := func(got ServicePIDs104, stable func() error) error {
				probes++
				if !preflightDone || reads != 2 || stages != 0 || got != snapshot || stable == nil {
					t.Fatalf("unexpected beforeStop call with snapshot %+v", got)
				}
				assertUnstaged()
				switch tc.name {
				case "guard_after":
					guardErr = lostGuard
				case "snapshot_after":
					state.WellBoard++
				case "read_error_after":
					readErr = lostRead
				case "callback_refusal":
					return fmt.Errorf("LAN probe: %w", refused)
				case "callback_and_guard_refusal":
					guardErr = lostGuard
					return fmt.Errorf("LAN probe: %w", refused)
				case "success":
					return stable()
				}
				return nil
			}
			if tc.name == "missing_check" {
				beforeStop = nil
			}
			stage := func(got manualBindRequest, _ func() error) (manualJournal, error) {
				stages++
				if probes != 1 || reads != 4 || got.services != plan || got.candidate != candidate {
					t.Fatal("staging reached without the completed check")
				}
				return manualJournal{}, stageReached
			}
			_, err := stopPreparedManualWithSteps(req, candidate, nil, read, guard, ready, stop, beforeStop, preflight, stage)
			for _, want := range tc.want {
				if !errors.Is(err, want) {
					t.Fatalf("error = %v, want %v", err, want)
				}
			}
			if reads != tc.reads || probes != tc.probes || stages != tc.stages || preflightDone != (tc.name != "missing_check") {
				t.Fatalf("calls: preflight=%t read=%d beforeStop=%d stage=%d", preflightDone, reads, probes, stages)
			}
			assertUnstaged()
		})
	}
}
