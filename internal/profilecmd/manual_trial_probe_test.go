package profilecmd

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestManualTrialProbe(t *testing.T) {
	refused := errors.New("synthetic probe or guard failure")
	for _, tc := range []struct {
		name  string
		want  error
		calls int
	}{
		{"stable", nil, 1}, {"no probe", errSetupConflict, 0}, {"pre guard", refused, 0}, {"post guard", refused, 1},
		{"probe error", refused, 1}, {"core replaced", errSetupConflict, 1}, {"manager replaced", errSetupConflict, 1},
		{"manifest changed", errSetupConflict, 1}, {"revision changed", errSetupConflict, 1}, {"runtime SHA mismatch", errSetupConflict, 0},
		{"guard lost during first runtime", refused, 0}, {"guard lost during second runtime", refused, 1},
		{"canceled during identity", context.Canceled, 0},
		{"timeout", context.DeadlineExceeded, 1}, {"already canceled", context.Canceled, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var order []string
			calls, reads := 0, 0
			guardLost := false
			digest := strings.Repeat("a", 64)
			current := active104{manager: 5, core: 6, digest: digest, revision: 1}
			guard := func(context.Context) error {
				order = append(order, "guard")
				if guardLost || tc.name == "pre guard" || (tc.name == "post guard" && calls == 1) {
					return refused
				}
				return nil
			}
			identity := func(running bool) (string, error) {
				if !running {
					t.Fatal("used pre-start identity")
				}
				order = append(order, "identity")
				if tc.name == "canceled during identity" {
					cancel()
				}
				return digest, nil
			}
			runtime := func(context.Context) (active104, error) {
				order = append(order, "runtime")
				reads++
				if (tc.name == "guard lost during first runtime" && reads == 1) || (tc.name == "guard lost during second runtime" && reads == 2) {
					guardLost = true
				}
				return current, nil
			}
			limit := time.Second
			if tc.name == "timeout" {
				limit = 50 * time.Millisecond
			}
			var probe func(context.Context) error = func(ctx context.Context) error {
				calls++
				order = append(order, "probe")
				if _, ok := ctx.Deadline(); !ok {
					t.Fatal("missing deadline")
				}
				switch tc.name {
				case "probe error":
					return refused
				case "core replaced":
					current.core++
				case "manager replaced":
					current.manager++
				case "manifest changed":
					digest = strings.Repeat("b", 64)
					current.digest = digest
				case "revision changed":
					current.revision++
				case "timeout":
					<-ctx.Done()
					return nil
				}
				return nil
			}
			if tc.name == "no probe" {
				probe = nil
			}
			if tc.name == "already canceled" {
				cancel()
			}
			if tc.name == "runtime SHA mismatch" {
				current.digest = strings.Repeat("b", 64)
			}
			err := runManualTrialProbe(ctx, limit, guard, identity, runtime, probe)
			if !errors.Is(err, tc.want) || calls != tc.calls {
				t.Fatalf("got %v with %d calls; want %v with %d", err, calls, tc.want, tc.calls)
			}
			switch tc.name {
			case "pre guard", "runtime SHA mismatch", "guard lost during first runtime":
				if switchFailure(true, err) != "probe_before" {
					t.Fatal("missing first runtime check failure")
				}
			case "post guard", "core replaced", "manager replaced", "manifest changed", "guard lost during second runtime":
				if switchFailure(true, err) != "probe_after" {
					t.Fatal("missing second runtime check failure")
				}
			}
			var wantOrder []string
			switch tc.name {
			case "stable", "probe error", "guard lost during second runtime":
				wantOrder = []string{"guard", "identity", "runtime", "guard", "probe", "guard", "identity", "runtime", "guard"}
			case "guard lost during first runtime":
				wantOrder = []string{"guard", "identity", "runtime", "guard"}
			case "canceled during identity":
				wantOrder = []string{"guard", "identity"}
			}
			if wantOrder != nil && !slices.Equal(order, wantOrder) {
				t.Fatalf("got order %v, want %v", order, wantOrder)
			}
		})
	}
}
