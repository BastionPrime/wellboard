package profilecmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/migration"
)

func TestManualInspectStopCLI(t *testing.T) {
	id := strings.Repeat("b", 32)
	for _, args := range [][]string{nil, {""}, {id, "force"}, {id[1:]}, {strings.ToUpper(id)}, {"../" + id}} {
		var out bytes.Buffer
		if rc, handled := ManualRecoveryCommand(append([]string{"migrate-manual-inspect-stop"}, args...), &out); !handled || rc != 1 || !strings.Contains(out.String(), `"error":"invalid"`) || strings.Contains(out.String(), id) {
			t.Fatal("invalid inspection request")
		}
	}
	for _, tc := range []struct {
		want string
		err  error
	}{
		{"", nil}, {"busy", errManualBusy}, {"identity_unverified", migration.ErrManualStopIdentity}, {"archive_unverified", migration.ErrManualStopArchive},
		{"services_unverified", migration.ErrManualStopServices}, {"inventory_unverified", migration.ErrAPKInventory}, {"kit_unverified", migration.ErrAPKKit},
		{"program_unverified", migration.ErrAPKConfigConflict}, {"uci_unverified", migration.ErrManualUCIChanged}, {"data_unstable", migration.ErrManualTreeChanged},
		{"inspection_failed", errors.New("private-name")}, {"inspection_failed", nil},
	} {
		var out bytes.Buffer
		called := 0
		rc := manualInspectStopCLI([]string{id}, &out, func(ctx context.Context, got string) (migration.ManualStopReport, error) {
			if _, ok := ctx.Deadline(); !ok || ctx.Err() != nil || got != id {
				t.Fatal("unexpected context or ID")
			}
			called++
			return migration.ManualStopReport{InventoryOnly: true, OriginalPackages: true, OriginalProgram: true, UCIFiles: 3, ServicesMatch: true, PolicyMatch: false, Changed: 2, ReturnVerified: tc.err == nil && tc.want != ""}, tc.err
		})
		var result map[string]any
		if called != 1 || (rc == 0) != (tc.want == "") || json.Unmarshal(out.Bytes(), &result) != nil || strings.Contains(out.String(), id) || strings.Contains(out.String(), "private") || result["return_verified"] != false || result["install_authorized"] != false || result["inventory_only"] != true {
			t.Fatal("wrong or unsafe response")
		}
		if tc.want == "" {
			if result["policy_match"] != false || result["services_match"] != true || result["changed"] != float64(2) {
				t.Fatal("hidden inventory differences")
			}
		} else if result["error"] != tc.want || len(result) != 4 {
			t.Fatalf("unexpected error: %v", result)
		}
	}
}
