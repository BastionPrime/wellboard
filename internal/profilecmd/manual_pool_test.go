package profilecmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/wellboard/wellboard/internal/migration"
)

func TestManualPoolCLIInvalid(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef"
	base := []string{id, "89", "14"}
	bad := [][]string{nil, base[:1], base[:2], {"bad", "89", "14"}, {"0123456789ABCDEF0123456789ABCDEF", "89", "14"}}
	for _, v := range []string{"", "0", "-1", "+1", "01", " 1", "1\n", "1.0", "0x1", "99999999999999999999999"} {
		bad = append(bad, []string{id, v, "14"}, []string{id, "89", v})
	}
	bad = append(bad, []string{id, "4097", "14"}, []string{id, "89", "1"}, []string{id, "89", "65"})
	for _, flag := range []string{"", "--preview", "--enable-auto", "--enable-auto=" + id + "x", "--restore-fixed=" + id[1:], "--enable-auto=" + id[1:] + "0"} {
		bad = append(bad, append(base, flag))
	}
	bad = append(bad, append(base, "--enable-auto="+id, "--restore-fixed="+id))
	for i, args := range bad {
		var out bytes.Buffer
		code := manualPoolCLI(args, &out, func(string, int, int, string) (migration.ManualPoolReport, error) {
			t.Fatalf("case %d: unexpected call", i)
			return migration.ManualPoolReport{}, nil
		})
		checkManualPoolJSON(t, code, out.Bytes(), migration.ManualPoolReport{}, "invalid")
	}
	var out bytes.Buffer
	code, handled := ManualRecoveryCommand([]string{"migrate-manual-pool"}, &out)
	if !handled {
		t.Fatal("missing recovery command")
	}
	checkManualPoolJSON(t, code, out.Bytes(), migration.ManualPoolReport{}, "invalid")
}

func TestManualPoolCLIReport(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef"
	preview := migration.ManualPoolReport{Rule: 1, Members: 2, Selectors: 3, SavedChoices: 4, Verified: true}
	auto := migration.ManualPoolReport{Rule: 4096, Members: 64, Selectors: 4, SavedChoices: 6, Verified: true, Attempted: true, Acknowledged: true, Automatic: true}
	fixed := auto
	fixed.Automatic = false
	for _, tc := range []struct {
		action string
		args   []string
		want   migration.ManualPoolReport
	}{
		{"preview", []string{id, "1", "2"}, preview},
		{"enable-auto", []string{id, "4096", "64", "--enable-auto=" + id}, auto},
		{"restore-fixed", []string{id, "4096", "64", "--restore-fixed=" + id}, fixed},
	} {
		check := func(r migration.ManualPoolReport, err error, failure string) {
			var out bytes.Buffer
			calls := 0
			code := manualPoolCLI(tc.args, &out, func(gotID string, rule, members int, action string) (migration.ManualPoolReport, error) {
				calls++
				if gotID != id || rule != tc.want.Rule || members != tc.want.Members || action != tc.action {
					t.Fatal("wrong request")
				}
				return r, err
			})
			if calls != 1 {
				t.Fatal("unexpected call count")
			}
			if failure != "" {
				r.Verified = false
				r.InstallAuthorized = false
			}
			checkManualPoolJSON(t, code, out.Bytes(), r, failure)
		}
		check(tc.want, nil, "")
		check(tc.want, errors.New(id+" private"), "pool_unverified")
		for _, mutate := range []func(*migration.ManualPoolReport){
			func(r *migration.ManualPoolReport) { r.Rule++ },
			func(r *migration.ManualPoolReport) { r.Members++ },
			func(r *migration.ManualPoolReport) { r.Selectors = 2 },
			func(r *migration.ManualPoolReport) { r.SavedChoices = r.Selectors },
			func(r *migration.ManualPoolReport) { r.InstallAuthorized = true },
			func(r *migration.ManualPoolReport) { r.Verified = false },
			func(r *migration.ManualPoolReport) { r.Attempted = !r.Attempted },
			func(r *migration.ManualPoolReport) { r.Acknowledged = !r.Acknowledged },
		} {
			r := tc.want
			mutate(&r)
			check(r, nil, "pool_unverified")
		}
		r := tc.want
		r.Automatic = !r.Automatic
		if tc.action == "preview" {
			check(r, nil, "")
		} else {
			check(r, nil, "pool_unverified")
			r.Acknowledged = false
			check(r, errors.New(id+" private"), "pool_unverified")
		}
	}
}

func checkManualPoolJSON(t *testing.T, code int, data []byte, r migration.ManualPoolReport, failure string) {
	t.Helper()
	want := map[string]any{
		"rule": float64(r.Rule), "members": float64(r.Members), "selectors": float64(r.Selectors),
		"saved_choices": float64(r.SavedChoices), "automatic": r.Automatic, "attempted": r.Attempted,
		"acknowledged": r.Acknowledged, "verified": r.Verified, "install_authorized": false,
	}
	wantCode := 0
	if failure != "" {
		wantCode = 1
		want["error"] = failure
	}
	var got map[string]any
	if code != wantCode || json.Unmarshal(data, &got) != nil || !reflect.DeepEqual(got, want) {
		t.Fatal("unexpected status or JSON")
	}
}
