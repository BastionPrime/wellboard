package profilecmd

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/wellboard/wellboard/internal/migration"
)

const transitName104 = "wb_return104"

type transitRun104 func(input string, args ...string) ([]byte, error)

type transit104 struct {
	run   transitRun104
	lan   []string
	owner string
}

func nftTransit104(input string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/sbin/nft", args...)
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"}
	cmd.Stdin = strings.NewReader(input)
	cmd.WaitDelay = time.Second
	return cmd.Output()
}

func (g transit104) rules() (string, string, error) {
	if _, err := hex.DecodeString(g.owner); err != nil || len(g.owner) != 64 || len(g.lan) == 0 || len(g.lan) > 120 {
		return "", "", errSetupConflict
	}
	tag := "wb:trial:" + g.owner
	batch := fmt.Sprintf("create table inet %s { comment %q; }\nadd chain inet %s transit { type filter hook forward priority -10; policy accept; }\n", transitName104, tag, transitName104)
	want := fmt.Sprintf("table inet %s { comment %q chain transit { type filter hook forward priority -10; policy accept;", transitName104, tag)
	seen := map[string]bool{}
	for _, dev := range g.lan {
		if !wanNamePattern.MatchString(dev) || dev == "lo" || seen[dev] {
			return "", "", errSetupConflict
		}
		seen[dev] = true
		batch += fmt.Sprintf("add rule inet %s transit iifname %q drop\n", transitName104, dev)
		want += fmt.Sprintf(" iifname %q drop", dev)
	}
	return batch, want + " } }", nil
}

func (g transit104) handle() (uint64, error) {
	raw, err := g.run("", "-j", "list", "tables")
	var result struct {
		NFTables []struct {
			Table *struct {
				Family, Name, Comment string
				Handle                uint64
			}
		} `json:"nftables"`
	}
	if err != nil || json.Unmarshal(raw, &result) != nil || result.NFTables == nil {
		return 0, errSetupConflict
	}
	var id uint64
	for _, row := range result.NFTables {
		t := row.Table
		if t == nil || t.Family != "inet" || t.Name != transitName104 {
			continue
		}
		if id != 0 || t.Handle == 0 || t.Comment != "wb:trial:"+g.owner {
			return 0, errSetupConflict
		}
		id = t.Handle
	}
	return id, nil
}

func (g transit104) verify(id uint64, want string) error {
	if id == 0 {
		return errSetupConflict
	}
	raw, err := g.run("", "-s", "-nn", "list", "table", "inet", transitName104)
	if err != nil || strings.Join(strings.Fields(string(raw)), " ") != want {
		return errSetupConflict
	}
	if current, err := g.handle(); err != nil || current != id {
		return errSetupConflict
	}
	return nil
}

// Keep the guard across failed or interrupted restores. A retry must find
// the same journal's complete rules, not merely a table with the same name.
func (g transit104) protect(rollback func() error) error {
	if rollback == nil {
		return errSetupConflict
	}
	id, want, err := g.acquire()
	if err != nil {
		return err
	}
	if err := rollback(); err != nil {
		return err
	}
	return g.release(id, want)
}

func (g transit104) acquire() (uint64, string, error) {
	batch, want, err := g.rules()
	if err != nil || g.run == nil {
		return 0, "", errSetupConflict
	}
	id, err := g.handle()
	if err != nil {
		return 0, "", err
	}
	if id == 0 {
		if _, err := g.run(batch, "-f", "-"); err != nil {
			return 0, "", errSetupConflict
		}
		id, err = g.handle()
		if err != nil {
			return 0, "", err
		}
	}
	if err := g.verify(id, want); err != nil {
		return 0, "", err
	}
	return id, want, nil
}

func (g transit104) release(id uint64, want string) error {
	if err := g.verify(id, want); err != nil {
		return err
	}
	if _, err := g.run("", "delete", "table", "inet", "handle", strconv.FormatUint(id, 10)); err != nil {
		return errSetupConflict
	}
	if after, err := g.handle(); err != nil || after != 0 {
		return errSetupConflict
	}
	return nil
}

func guardRollback104(rollback func() error) error {
	lan, owner, err := migration.RecoveryTransit104()
	if err != nil {
		return err
	}
	if lan == "" {
		return rollback()
	}
	guard := transit104{run: nftTransit104, lan: strings.Split(lan, ","), owner: owner}
	return guard.recover(rollback, func() bool {
		expected, policy, err := migration.PreparedLAN104()
		if err != nil || expected != lan || migration.CheckRecoveryBaseline104() != nil {
			return false
		}
		live, err := runningServices104()
		return err == nil && live.Nikki > 1 && live.NikkiSupervisor > 1 && live.NikkiPolicy == policy && live.NikkiLAN == lan
	})
}

func (g transit104) recover(rollback func() error, originalRunning func() bool) error {
	if rollback == nil || originalRunning == nil || g.run == nil {
		return errSetupConflict
	}
	id, err := g.handle()
	if err != nil {
		return err
	}
	// A failed preflight can leave the journal published but Nikki untouched.
	if id == 0 && originalRunning() {
		return rollback()
	}
	return g.protect(rollback)
}
