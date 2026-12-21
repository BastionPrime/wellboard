package main

import (
	"bufio"
	"bytes"
	"context"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/wellboard/wellboard/internal/apply"
	"github.com/wellboard/wellboard/internal/cli"
	c "github.com/wellboard/wellboard/internal/contracts"
	"github.com/wellboard/wellboard/internal/coreclient"
	"github.com/wellboard/wellboard/internal/model"
)

type diagnosticNetwork interface {
	VerifyActive(context.Context, string, uint64, bool) error
	Channels(context.Context, string, uint64) []c.WANChannel
}

type systemChecks struct {
	plan          func(context.Context) (apply.Plan, error)
	lookup        func(apply.Plan) (coreclient.ManifestIdentity, bool)
	live          func(context.Context) (coreclient.ManifestIdentity, error)
	network       diagnosticNetwork
	subscriptions func(model.Profile) []c.SubscriptionCheck
	diskDir       string
	slot          chan struct{}
}

func newSystemChecks(sm *apply.SafeManager, local apply.Local, subscriptions func(model.Profile) []c.SubscriptionCheck, dir string) *systemChecks {
	network, _ := local.Network.(diagnosticNetwork)
	return &systemChecks{plan: sm.ConfirmedPlan, lookup: local.Verified.Lookup, live: local.Core.SettledManifest, network: network, subscriptions: subscriptions, diskDir: dir, slot: make(chan struct{}, 1)}
}

func (s *systemChecks) Run(ctx context.Context, _ string, _ c.Request) (any, error) {
	select {
	case s.slot <- struct{}{}:
		defer func() { <-s.slot }()
	default:
		return nil, c.ErrConflict
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	plan, err := s.plan(ctx)
	if err != nil {
		return nil, c.ErrConflict
	}
	p, err := cli.ReadProfile(bytes.NewReader(plan.Profile))
	if err != nil {
		return nil, model.ErrProfile
	}
	want, verified := s.lookup(plan)
	report := c.Diagnostics{Revision: p.Revision, Healthy: true}
	add := func(id, state string) {
		report.Checks = append(report.Checks, c.DiagnosticCheck{ID: id, State: state})
		if state != "ok" && state != "disabled" {
			report.Healthy = false
		}
	}
	add("profile", "ok")
	network, wan := "unknown", "unknown"
	var channels []c.WANChannel
	if s.network != nil {
		if err := s.network.VerifyActive(ctx, p.ID, p.Revision, p.Standalone()); err == nil {
			network = "ok"
		} else {
			network = "failed"
		}
		channels = s.network.Channels(ctx, p.ID, p.Revision)
		wan = wanState(channels)
	}
	live, err := s.live(ctx)
	switch {
	case err != nil:
		add("core", "failed")
	case !verified:
		add("core", "unknown")
	case live != want || want.Revision != p.Revision:
		add("core", "failed")
	default:
		add("core", "ok")
	}
	add("network", network)
	add("wan", wan)
	add("subscriptions", subscriptionState(p, s.subscriptions(p), time.Now().Unix()))
	report.AvailableMemoryKiB = memoryKiB()
	report.AvailableDiskKiB = diskKiB(s.diskDir)
	add("memory", resourceState(report.AvailableMemoryKiB))
	add("disk", resourceState(report.AvailableDiskKiB))
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	// A WAN transition or Core restart can invalidate good observations without changing the saved revision.
	if network == "ok" {
		if e := s.network.VerifyActive(ctx, p.ID, p.Revision, p.Standalone()); e != nil || !slices.Equal(channels, s.network.Channels(ctx, p.ID, p.Revision)) {
			return nil, c.ErrConflict
		}
	}
	if err == nil && verified && live == want {
		if end, e := s.live(ctx); e != nil || end != want {
			return nil, c.ErrConflict
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	current, err := s.plan(ctx)
	if err != nil || !bytes.Equal(plan.Profile, current.Profile) || !maps.Equal(plan.Sources, current.Sources) {
		return nil, c.ErrConflict
	}
	if end, ok := s.lookup(current); ok != verified || end != want {
		return nil, c.ErrConflict
	}
	return report, nil
}

func wanState(rows []c.WANChannel) string {
	if len(rows) == 0 {
		return "unknown"
	}
	state := "ok"
	for _, row := range rows {
		if row.Link == "down" || row.Route == "mismatch" || row.Route == "down" || row.Tracking == "offline" {
			return "failed"
		}
		if row.Link != "up" || row.Route != "matched" || row.Tracking != "online" {
			state = "unknown"
		}
	}
	return state
}

func subscriptionState(p model.Profile, rows []c.SubscriptionCheck, now int64) string {
	byID := make(map[string]c.SubscriptionCheck, len(rows))
	for _, r := range rows {
		byID[r.ID] = r
	}
	enabled, unknown := false, false
	for _, sub := range p.Subscriptions {
		if !sub.Enabled {
			continue
		}
		enabled = true
		if sub.Unavailable != "" || sub.ExpiresAt > 0 && sub.ExpiresAt <= now {
			return "failed"
		}
		row, ok := byID[sub.ID]
		if !ok || sub.AutoMinutes == 0 {
			unknown = true
			continue
		}
		if row.Result != "updated" && row.Result != "unchanged" {
			return "failed"
		}
		if row.Attempt <= 0 || row.Attempt > now || row.Success != row.Attempt || row.Next <= now {
			unknown = true
		}
	}
	if !enabled {
		return "disabled"
	}
	if unknown {
		return "unknown"
	}
	return "ok"
}

func resourceState(n *uint64) string {
	if n == nil {
		return "unknown"
	}
	if *n == 0 {
		return "failed"
	}
	return "ok"
}
func memoryKiB() *uint64 {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return nil
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) == 3 && fields[0] == "MemAvailable:" && fields[2] == "kB" {
			if n, err := strconv.ParseUint(fields[1], 10, 53); err == nil {
				return &n
			}
		}
	}
	return nil
}
func diskKiB(dir string) *uint64 {
	var st syscall.Statfs_t
	if syscall.Statfs(dir, &st) != nil || st.Bsize <= 0 || st.Bavail > ^uint64(0)/uint64(st.Bsize) {
		return nil
	}
	n := st.Bavail * uint64(st.Bsize) / 1024
	if n >= 1<<53 {
		return nil
	}
	return &n
}
