package profilecmd

import (
	"encoding/json"
	"io"
	"os"
	"strconv"

	"github.com/wellboard/wellboard/internal/migration"
)

func executeManualPool(id string, rule, members int, action string) (migration.ManualPoolReport, error) {
	var report migration.ManualPoolReport
	if os.Getuid() != 0 || os.Geteuid() != 0 {
		return report, errSetupConflict
	}
	err := guardedManualRecovery("/var/run", "/var/lock", cleanUCI104, func(check func() error) error {
		var err error
		report, err = migration.ManualPool(id, rule, members, action, runningServices104, check)
		return err
	})
	return report, err
}

func manualPoolCLI(args []string, out io.Writer, run func(string, int, int, string) (migration.ManualPoolReport, error)) int {
	if out == nil {
		return 1
	}
	var result struct {
		migration.ManualPoolReport
		Error string `json:"error,omitempty"`
	}
	fail := func(code string) int {
		result.Error = code
		result.Verified = false
		result.InstallAuthorized = false
		_ = json.NewEncoder(out).Encode(result)
		return 1
	}
	if len(args) < 3 || len(args) > 4 || !validWatchID(args[0]) || run == nil {
		return fail("invalid")
	}
	rule, err := strconv.Atoi(args[1])
	if err != nil || rule < 1 || rule > 4096 || strconv.Itoa(rule) != args[1] {
		return fail("invalid")
	}
	members, err := strconv.Atoi(args[2])
	if err != nil || members < 2 || members > 64 || strconv.Itoa(members) != args[2] {
		return fail("invalid")
	}
	action := "preview"
	if len(args) == 4 {
		switch args[3] {
		case "--enable-auto=" + args[0]:
			action = "enable-auto"
		case "--restore-fixed=" + args[0]:
			action = "restore-fixed"
		default:
			return fail("invalid")
		}
	}
	r, err := run(args[0], rule, members, action)
	result.ManualPoolReport = r
	if err != nil || !r.Verified || r.Rule != rule || r.Members != members || r.InstallAuthorized ||
		r.Selectors < 3 || r.SavedChoices <= r.Selectors {
		return fail("pool_unverified")
	}
	if action == "preview" {
		if r.Attempted || r.Acknowledged {
			return fail("pool_unverified")
		}
	} else if !r.Attempted || !r.Acknowledged || r.Automatic != (action == "enable-auto") {
		return fail("pool_unverified")
	}
	if json.NewEncoder(out).Encode(result) != nil {
		return 1
	}
	return 0
}
