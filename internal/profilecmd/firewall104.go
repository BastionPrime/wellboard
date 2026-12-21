package profilecmd

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/wellboard/wellboard/internal/migration"
)

type firewallRun104 func(string, ...string) ([]byte, error)

func firewallHooks104(raw []byte) (ready, stale bool) {
	var table struct {
		NFTables []struct {
			Chain *struct {
				Family, Table, Name, Type, Hook, Policy string
				Prio                                    *int
			}
			Rule *struct{ Family, Table, Chain, Comment string }
		} `json:"nftables"`
	}
	if json.Unmarshal(raw, &table) != nil {
		return false, false
	}
	hooks := map[string]bool{"input": false, "output": false, "forward": false}
	for _, entry := range table.NFTables {
		if r := entry.Rule; r != nil && r.Family == "inet" && r.Table == "fw4" && r.Chain == "input" && (r.Comment == "wellboard:tproxy" || r.Comment == "wellboard:redirect") {
			stale = true
		}
		c := entry.Chain
		if c == nil {
			continue
		}
		seen, required := hooks[c.Name]
		if !required {
			continue
		}
		if seen || c.Family != "inet" || c.Table != "fw4" || c.Type != "filter" || c.Hook != c.Name || c.Prio == nil || *c.Prio != 0 || (c.Policy != "drop" && c.Policy != "accept") {
			return false, false
		}
		hooks[c.Name] = true
	}
	return hooks["input"] && hooks["output"] && hooks["forward"], stale
}

func checkFirewall104(run firewallRun104, repair bool) error {
	const nft = "/usr/sbin/nft"
	if _, err := run("/etc/init.d/firewall", "enabled"); err != nil {
		return errSetupConflict
	}
	tables, err := run(nft, "list", "tables")
	if err != nil {
		return errSetupConflict
	}
	present := false
	for _, line := range strings.Split(strings.TrimSpace(string(tables)), "\n") {
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 3 || fields[0] != "table" {
			return errSetupConflict
		}
		if fields[1] == "inet" && fields[2] == "fw4" {
			present = true
		}
	}
	if present {
		raw, err := run(nft, "-j", "list", "table", "inet", "fw4")
		if err != nil {
			return errSetupConflict
		}
		ready, stale := firewallHooks104(raw)
		if !ready {
			return errSetupConflict
		}
		if !stale {
			return nil
		}
	}
	if !repair {
		return errSetupConflict
	}
	if changes, err := run("/sbin/uci", "-q", "changes"); err != nil || len(changes) != 0 {
		return errSetupConflict
	}
	if _, err := run("/sbin/fw4", "check"); err != nil {
		return errSetupConflict
	}
	if _, err := run("/etc/init.d/firewall", "reload"); err != nil {
		return errSetupConflict
	}
	return checkFirewall104(run, false)
}

func candidateFirewall104() error {
	if migration.CandidateProbe104 == "" {
		return errSetupConflict
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/sbin/nft", "-c", "-f", "-")
	cmd.Stdin = strings.NewReader(migration.CandidateProbe104)
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"}
	cmd.WaitDelay = time.Second
	return cmd.Run()
}

func firewall104(repair bool) error {
	if _, err := os.Lstat("/usr/share/nftables.d/chain-pre/input/95-wellboard.nft"); !errors.Is(err, os.ErrNotExist) {
		return errSetupConflict
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return checkFirewall104(func(path string, args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, path, args...)
		cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"}
		cmd.WaitDelay = time.Second
		return cmd.Output()
	}, repair)
}
