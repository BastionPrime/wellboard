package profilecmd

import (
	"context"
	"errors"
	"strings"

	"github.com/wellboard/wellboard/internal/coreclient"
	"github.com/wellboard/wellboard/internal/migration"
)

type confirmation104 struct {
	confirm func(func() error) error
	state   func() (string, error)
	pending func() (string, string, error)
	run     transitRun104
	read    func() (active104, error)
	probe   func(context.Context, uint64) error
}

func (c confirmation104) apply() error {
	var guard transit104
	releasing := false
	err := c.confirm(func() error {
		lan, owner, err := c.pending()
		if err != nil || (lan == "") != (owner == "") {
			return errSetupConflict
		}
		guard = transit104{run: c.run, owner: owner}
		id, err := guard.handle()
		if err != nil || (lan == "") != (id == 0) {
			return errSetupConflict
		}
		var want string
		if lan != "" {
			guard.lan = strings.Split(lan, ",")
			_, want, err = guard.rules()
			if err != nil || guard.verify(id, want) != nil {
				return errSetupConflict
			}
		}
		var last active104
		read := func() (active104, error) {
			var e error
			last, e = c.read()
			return last, e
		}
		if err := probeActive104(read, c.probe); err != nil {
			return err
		}
		current, tag, err := c.pending()
		if err != nil || current != lan || tag != owner {
			return errSetupConflict
		}
		if lan != "" {
			releasing = true
			if err := guard.release(id, want); err != nil {
				return err
			}
		}
		after, err := c.read()
		if err != nil || after != last {
			return errSetupConflict
		}
		if left, err := guard.handle(); err != nil || left != 0 {
			return errSetupConflict
		}
		return nil
	})
	if err == nil || !releasing {
		return err
	}
	// A failed directory sync may already have published trial.confirmed.
	state, e := c.state()
	if e == nil && state == "confirmed" {
		return err
	}
	if _, _, protectErr := guard.acquire(); protectErr != nil {
		return errors.Join(err, migration.ErrRollbackFailed104)
	}
	return err
}

func confirmActive104() error {
	client := coreclient.New("/var/run/wellboard/core.sock")
	c := confirmation104{confirm: migration.ConfirmTrial104, state: migration.WatchState104, pending: migration.PendingTransit104, run: nftTransit104, read: readActive104, probe: client.ProbeExits}
	return c.apply()
}
