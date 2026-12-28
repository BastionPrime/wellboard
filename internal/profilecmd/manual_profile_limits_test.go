package profilecmd

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/wellboard/wellboard/internal/model"
)

func TestManualProfileWindows(t *testing.T) {
	for _, mode := range []string{"manual", "legacy", "expired_prepare", "expired_check", "expired_recheck", "drift"} {
		t.Run(mode, func(t *testing.T) {
			h, _ := fixture(t)
			stage := t.TempDir()
			p := model.Profile{ID: "initial", SchemaVersion: 1, Revision: 1, DefaultAction: model.RouteAction{Kind: "BLOCK"}}
			preview := setupPreview{LAN: "br-lan", WAN: "wan", Port: 7893, IPv6: true, tables: [2]int{11, 12}}
			var initial, network context.Context
			var stats manualCompileStats
			limits := manualProfileWindows()
			if limits.prepare != time.Minute || limits.network != 30*time.Second {
				t.Fatal("unexpected manual deadlines")
			}
			switch mode {
			case "expired_prepare":
				limits.prepare = 10 * time.Millisecond
			case "expired_check", "expired_recheck":
				limits.network = 20 * time.Millisecond
			}
			inspections, checks := 0, 0
			inspect := func(ctx context.Context) (setupPreview, error) {
				inspections++
				if inspections == 1 {
					initial = ctx
					return preview, nil
				}
				if ctx != network {
					t.Fatal("network recheck was given extra time")
				}
				if mode == "expired_recheck" {
					<-ctx.Done()
				}
				current := preview
				if mode == "drift" {
					current.tables[0]++
				}
				return current, nil
			}
			stageGeo := func(string, model.Profile) error {
				if mode == "expired_prepare" {
					<-initial.Done()
				}
				return nil
			}
			check := func(ctx context.Context, _ string) error {
				checks++
				network = ctx
				deadline, ok := ctx.Deadline()
				if !ok || time.Until(deadline) > 30*time.Second {
					t.Fatal("unbounded network check")
				}
				if mode == "legacy" {
					if ctx != initial {
						t.Fatal("legacy budget changed")
					}
				} else if ctx == initial || !errors.Is(initial.Err(), context.Canceled) {
					t.Fatal("manual network check shared preparation deadline")
				}
				if mode == "expired_check" {
					<-ctx.Done()
				}
				return nil
			}
			prepare := h.prepareTimedProfile(stageGeo, inspect, check, nil, &stats, limits)
			if mode == "legacy" {
				prepare = h.prepareCategories104(stageGeo, inspect, check)
			}
			err := prepare(stage, p)
			switch mode {
			case "expired_prepare", "expired_check", "expired_recheck":
				if !errors.Is(err, context.DeadlineExceeded) || !stats.TimedOut || stats.Phase == "verified" {
					t.Fatal("accepted expired stage", err, stats)
				}
				if mode == "expired_prepare" && checks != 0 || mode == "expired_check" && inspections != 1 {
					t.Fatal("continued after deadline")
				}
			case "drift":
				if !errors.Is(err, errSetupConflict) || stats.Phase != "network_recheck" || stats.TimedOut {
					t.Fatal("missed topology change", err, stats)
				}
			default:
				if err != nil || inspections != 2 || checks != 1 || network.Err() == nil || stats.TimedOut {
					t.Fatal("incomplete checks", err, stats)
				}
			}
		})
	}
}
