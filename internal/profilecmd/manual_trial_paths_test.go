package profilecmd

import (
	"context"
	"errors"
	"testing"

	"github.com/wellboard/wellboard/internal/migration"
)

func TestTrialBeforeStopPaths(t *testing.T) {
	for _, mode := range []string{"ok", "Nikki off", "changed before", "changed during", "guard", "router", "LAN", "missing LAN", "late"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			want := migration.ServicePIDs104{Nikki: 43, NikkiSupervisor: 42, NikkiPolicy: "core-only", WellBoard: 45}
			if mode == "Nikki off" {
				want = migration.ServicePIDs104{WellBoard: 45}
			}
			state := want
			if mode == "changed before" {
				state.Nikki++
			}
			var paths string
			read := func(c context.Context) (migration.ServicePIDs104, error) {
				if c != ctx {
					t.Fatal("wrong context")
				}
				return state, nil
			}
			guard := func() error {
				if mode == "guard" && paths != "" {
					return errSetupConflict
				}
				return nil
			}
			router := func(context.Context) error {
				paths += "R"
				if mode == "router" {
					return errManualInternet
				}
				return nil
			}
			lan := func(context.Context) error {
				paths += "L"
				switch mode {
				case "changed during":
					state.NikkiSupervisor++
				case "LAN":
					return errManualInternet
				case "late":
					cancel()
				}
				return nil
			}
			if mode == "missing LAN" {
				lan = nil
			}
			err := checkTrialBeforeStop(ctx, want, guard, read, router, lan)
			expected := "RL"
			switch mode {
			case "missing LAN", "Nikki off", "changed before":
				expected = ""
			case "router", "guard":
				expected = "R"
			}
			if (err == nil) != (mode == "ok") || paths != expected {
				t.Fatalf("paths=%s, err=%v", paths, err)
			}
		})
	}
}

func TestTrialActivePaths(t *testing.T) {
	for _, mode := range []string{"ok", "bad plan", "missing router", "missing LAN", "router", "LAN", "cancel", "drift", "guard lost"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			order := ""
			inspect := func(context.Context) (string, error) {
				order += "I"
				if mode == "bad plan" || (mode == "guard lost" && len(order) > 1) {
					return "", errSetupConflict
				}
				if mode == "drift" && len(order) > 1 {
					return "other", nil
				}
				return "same", nil
			}
			probe := func(name, tag string) func(context.Context) error {
				return func(c context.Context) error {
					order += tag
					if _, ok := c.Deadline(); !ok {
						t.Fatal("no deadline")
					}
					if name == mode {
						return errors.New("synthetic probe error")
					}
					if mode == "cancel" {
						cancel()
					}
					return nil
				}
			}
			router, lan := probe("router", "R"), probe("LAN", "L")
			if mode == "missing router" {
				router = nil
			}
			if mode == "missing LAN" {
				lan = nil
			}
			err := checkTrialActivePaths(ctx, inspect, router, lan)
			if mode == "bad plan" && switchFailure(true, err) != "active_plan_before" ||
				(mode == "drift" || mode == "guard lost") && switchFailure(true, err) != "active_plan_after" {
				t.Fatal("missing routing check stage")
			}
			want := "IRLI"
			switch mode {
			case "bad plan":
				want = "I"
			case "missing router", "missing LAN":
				want = ""
			case "cancel", "router":
				want = "IR"
			case "LAN":
				want = "IRL"
			}
			if (err == nil) != (mode == "ok") || order != want {
				t.Fatalf("order=%s, err=%v", order, err)
			}
		})
	}
}
