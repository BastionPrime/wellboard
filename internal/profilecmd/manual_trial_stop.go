package profilecmd

import (
	"context"
	"errors"

	"github.com/wellboard/wellboard/internal/migration"
)

func stopRunningTrial(ctx context.Context, locks serviceLocks104, check, marker func() error, identity func(bool) (string, error)) error {
	return trialStop{
		check: check, marker: marker, identity: identity, uci: migration.CheckTrialUCI, stopped: manualPackageStopped, verify: verifyOff104,
		afterOff: trialStoppedUnderLock,
		runtime:  func() (active104, error) { return readTrialRuntime(ctx) },
		disable:  func(authorize func() error) error { return locks.disableTrial(ctx, authorize) },
	}.run()
}

type trialStop struct {
	uci                                      func(bool) error
	check, marker, stopped, verify, afterOff func() error
	identity                                 func(bool) (string, error)
	runtime                                  func() (active104, error)
	disable                                  func(func() error) error
}

func (s trialStop) run() error {
	if err := s.check(); err != nil {
		return err
	}
	if s.stopped() == nil {
		return nil
	}
	if err := s.marker(); err != nil {
		return err
	}
	before, err := s.runtime()
	if err != nil || before.core <= 1 || before.manager <= 1 || before.core == before.manager || before.revision != 1 || len(before.digest) != 64 {
		return errSetupConflict
	}
	sha, err := s.identity(false)
	if err != nil {
		return err
	}
	if sha != before.digest {
		return errSetupConflict
	}
	if err := s.check(); err != nil {
		return err
	}
	// Both procd locks stay held across authorization and shutdown.
	authorize := func(retry bool) error {
		after, err := s.runtime()
		if err != nil || before != after {
			return errSetupConflict
		}
		if err := s.marker(); err != nil {
			return err
		}
		return s.uci(retry)
	}
	if err := s.disable(func() error { return authorize(false) }); err != nil {
		// Only the original invocation can retry, without dropping any lock.
		// A failed guard, a fresh disabled install or a changed process never qualifies.
		if !errors.Is(err, errTrialCommandFailed) {
			return err
		}
		if retryErr := s.retryCommitted(before, func() error { return authorize(true) }); retryErr != nil {
			return errors.Join(err, retryErr)
		}
	}
	afterOff := s.afterOff
	if afterOff == nil {
		afterOff = s.stopped
	}
	for _, guard := range []func() error{s.check, s.marker, s.verify, afterOff, s.check, s.marker} {
		if err := guard(); err != nil {
			return err
		}
	}
	return nil
}

func (s trialStop) retryCommitted(before active104, authorize func() error) error {
	if err := s.check(); err != nil {
		return err
	}
	if err := s.marker(); err != nil {
		return err
	}
	if s.stopped() == nil {
		return nil
	}
	sha, err := s.identity(true)
	if err != nil {
		return err
	}
	if sha != before.digest {
		return errSetupConflict
	}
	if err := s.check(); err != nil {
		return err
	}
	return s.disable(authorize)
}

func trialOffVerified() error {
	if err := verifyOff104(); err != nil {
		return err
	}
	return trialStoppedUnderLock()
}

func trialStoppedUnderLock() error {
	if err := manualProcessesStoppedUnderLock(true); err != nil {
		return err
	}
	return checkFirewallSystem104(manualFirewallReady)
}
