package profilecmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/migration"
)

func TestManualAbortArguments(t *testing.T) {
	id := strings.Repeat("a", 32)
	const gateway = "192.168.1.1"
	ref := "--geoip-sha256=" + strings.Repeat("b", 64)
	consent := manualAbortConsent + id
	for _, args := range [][]string{
		{manualCheckAbortCommand}, {manualConfirmAbortCommand}, {manualCheckAbortCommand, id, gateway},
		{manualConfirmAbortCommand, id, gateway, ref}, {manualCheckAbortCommand, id, gateway, ref, consent},
		{manualConfirmAbortCommand, id, gateway, ref, manualAbortConsent + strings.Repeat("b", 32)},
		{manualConfirmAbortCommand, id, gateway, ref, "--force"}, {manualConfirmAbortCommand, id, gateway, ref, consent, consent},
		{manualConfirmAbortCommand, id, gateway, ref[1:], consent}, {manualConfirmAbortCommand, id, gateway, ref, ref, consent},
		{manualCheckAbortCommand, id, "8.8.8.8", ref}, {manualCheckAbortCommand, id, "::1", ref},
		{manualCheckAbortCommand, id[1:], gateway, ref}, {manualCheckAbortCommand, id, gateway, strings.ToUpper(ref)},
	} {
		var out bytes.Buffer
		rc, handled := ManualRecoveryCommand(args, &out)
		if !handled || rc != 1 || !strings.Contains(out.String(), `"error":"invalid"`) || strings.Contains(out.String(), id) || strings.Contains(out.String(), gateway) {
			t.Fatal("invalid cancellation input")
		}
	}
}

func TestManualAbortCLI(t *testing.T) {
	id := strings.Repeat("a", 32)
	digest := strings.Repeat("b", 64)
	const gateway = "192.168.1.1"
	for _, commit := range []bool{false, true} {
		args := []string{id, gateway, "--geoip-sha256=" + digest}
		if commit {
			args = append(args, manualAbortConsent+id)
		}
		for _, tc := range []struct {
			err  error
			want string
		}{
			{nil, ""}, {errManualBusy, "busy"}, {errManualInternet, "connectivity_unverified"},
			{migration.ErrSnapshotPublished, "return_state_uncertain"}, {migration.ErrManualTreeChanged, "data_unstable"},
			{migration.ErrManualStopIdentity, "identity_unverified"}, {migration.ErrManualStopServices, "services_unverified"},
			{migration.ErrManualUCIChanged, "uci_unverified"}, {errors.New("private-name"), "return_unverified"},
		} {
			var out bytes.Buffer
			calls := 0
			rc := manualAbortCLI(args, &out, commit, func(ctx context.Context, got string, addr netip.Addr, pin string, allow bool) error {
				calls++
				if _, ok := ctx.Deadline(); !ok || ctx.Err() != nil || got != id || addr.String() != gateway || pin != digest || allow != commit {
					t.Fatal("wrong authorization")
				}
				return tc.err
			})
			var result map[string]any
			if calls != 1 || (rc == 0) != (tc.err == nil) || json.Unmarshal(out.Bytes(), &result) != nil || result["install_authorized"] != false || result["return_verified"] != (tc.err == nil && commit) {
				t.Fatal("unsafe cancellation result")
			}
			for _, sensitive := range []string{id, digest, gateway, "private-name"} {
				if strings.Contains(out.String(), sensitive) {
					t.Fatal("leaked sensitive input")
				}
			}
			if tc.err == nil {
				if result["closed"] != commit || result["paths_verified"] != true || len(result) != 4 {
					t.Fatal("incomplete verification status")
				}
			} else if result["error"] != tc.want || len(result) != 3 {
				t.Fatal("wrong failure category")
			}
		}
	}
}
