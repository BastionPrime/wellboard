package profilecmd

import (
	"context"
	"os/exec"
	"strings"
	"time"

	"github.com/wellboard/wellboard/internal/migration"
)

type handoff104 struct {
	lan, policy                       string
	read                              func() (migration.ServicePIDs104, error)
	off, watch, stop, baseline, clean func() error
	ready                             func() (migration.ServicePlan104, error)
	pending                           func() (string, string, error)
	run                               transitRun104
	before                            migration.ServicePIDs104
	guard                             transit104
	id                                uint64
	want                              string
}

func (h *handoff104) check() error {
	if h.baseline() != nil || h.clean == nil || h.clean() != nil {
		return errSetupConflict
	}
	if h.lan == "" {
		return h.off()
	}
	if h.id == 0 {
		state, err := h.read()
		if err != nil || state.WellBoard != 0 || state.Nikki <= 1 || state.NikkiSupervisor <= 1 || state.NikkiPolicy != h.policy || state.NikkiLAN != h.lan {
			return errSetupConflict
		}
		h.before = state
		return nil
	}
	if h.off() != nil {
		return errSetupConflict
	}
	return h.protected()
}

func (h *handoff104) protected() error {
	lan, owner, err := h.pending()
	if err != nil || lan != h.lan || owner != h.guard.owner {
		return errSetupConflict
	}
	return h.guard.verify(h.id, h.want)
}

func (h *handoff104) begin() error {
	if h.watch() != nil {
		return errSetupConflict
	}
	if h.lan == "" {
		return nil
	}
	plan, err := h.ready()
	if err != nil || !plan.Nikki || plan.NikkiPolicy != h.policy || h.before.Nikki <= 1 || h.id != 0 {
		return errSetupConflict
	}
	lan, owner, err := h.pending()
	if err != nil || lan != h.lan || h.clean() != nil {
		return errSetupConflict
	}
	h.guard = transit104{run: h.run, lan: strings.Split(lan, ","), owner: owner}
	h.id, h.want, err = h.guard.acquire()
	if err != nil {
		return err
	}
	current, err := h.read()
	if err != nil || current != h.before || h.protected() != nil || h.clean() != nil {
		return errSetupConflict
	}
	if err := h.stop(); err != nil {
		return err
	}
	return h.check()
}

func (l serviceLocks104) stopNikki() error {
	if l["wellboard-install"] == nil || l["procd_wellboard"] == nil || l["procd_wellboard-core"] == nil {
		return errSetupConflict
	}
	return l.withService("/var/lock", "nikki", func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "/etc/init.d/nikki", "stop")
		cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"}
		if err := cmd.Run(); err != nil {
			return err
		}
		for i := 0; i < 20 && ctx.Err() == nil; i++ {
			if stoppedUCI104() == nil {
				return nil
			}
			time.Sleep(250 * time.Millisecond)
		}
		return errSetupConflict
	})
}
