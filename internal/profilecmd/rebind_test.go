package profilecmd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/wellboard/wellboard/internal/apply"
	"github.com/wellboard/wellboard/internal/store"
)

func TestVerifyRebind(t *testing.T) {
	h, raw := fixture(t)
	acceptanceSources(t, h, raw)
	var plan apply.Plan
	if err := json.Unmarshal(call(t, h, "resolve", raw, true), &plan); err != nil {
		t.Fatal(err)
	}
	plan.Profile = raw
	compile := func() (string, []byte) {
		t.Helper()
		var a artifacts
		if err := json.Unmarshal(call(t, h, "compile", encode(t, plan), true), &a); err != nil {
			t.Fatal(err)
		}
		return a.Core.SHA256, read(t, filepath.Join(h.artifacts, a.Core.ConfigRef+".json"))
	}
	previous, old := compile()
	const live = "0 02:00:00:00:00:01 192.168.1.11 * *\n0 02:00:00:00:00:02 192.168.1.2 * *\n"
	write(t, h.leases, live)
	current, next := compile()
	if previous == current || !bytes.Contains(old, []byte("SRC-IP-CIDR,192.168.1.1/32")) || !bytes.Contains(next, []byte("SRC-IP-CIDR,192.168.1.11/32")) {
		t.Fatal("fixture did not change source-IP rules")
	}
	req := rebindRequest{Plan: plan, Previous: previous, Current: current}
	restored := rebindRequest{Plan: plan, Previous: current, Current: current}
	write(t, h.leases, strings.SplitAfter(live, "\n")[0])
	offline, _ := compile()
	call(t, h, "verify-dhcp-return", encode(t, restored), false)
	call(t, h, "verify-dhcp-return", encode(t, rebindRequest{Plan: plan, Previous: offline, Current: offline}), true)
	t.Run("same device offline before and after", func(t *testing.T) {
		write(t, h.leases, "0 02:00:00:00:00:01 192.168.1.1 * *\n")
		offlinePrevious, _ := compile()
		write(t, h.leases, strings.SplitAfter(live, "\n")[0])
		call(t, h, "verify-rebind", encode(t, rebindRequest{Plan: plan, Previous: offlinePrevious, Current: offline}), true)

		// One bound ID before and after is not enough: it must be the same ID.
		write(t, h.leases, strings.SplitAfter(live, "\n")[1])
		replaced, _ := compile()
		call(t, h, "verify-rebind", encode(t, rebindRequest{Plan: plan, Previous: offlinePrevious, Current: replaced}), false)
		call(t, h, "verify-dhcp-return", encode(t, rebindRequest{Plan: plan, Previous: offline, Current: offline}), false)

		write(t, h.leases, live)
		call(t, h, "verify-rebind", encode(t, rebindRequest{Plan: plan, Previous: offlinePrevious, Current: current}), false)
	})
	write(t, h.leases, live)
	call(t, h, "verify-dhcp-return", encode(t, restored), true)
	call(t, h, "verify-dhcp-return", encode(t, req), false)
	call(t, h, "verify-rebind", encode(t, restored), false)
	write(t, h.leases, "0 02:00:00:00:00:01 192.168.1.13 * *\n"+live)
	call(t, h, "verify-dhcp-return", encode(t, restored), false)
	write(t, h.leases, live)
	call(t, h, "verify-rebind", encode(t, req), true)
	if req.Previous != store.Digest(old) || req.Current != store.Digest(next) {
		t.Fatal("invalid fixture digest")
	}
	write(t, h.leases, live+"0 02:00:00:00:00:03 192.168.1.12 * *\n")
	call(t, h, "verify-rebind", encode(t, req), true)
	write(t, h.leases, live)
	previousPath := filepath.Join(h.artifacts, previous+".json")
	for _, tc := range []struct{ name, leases string }{
		{"lost lease", strings.SplitAfter(live, "\n")[0]},
		{"new owner", "0 02:00:00:00:00:01 192.168.1.2 * *\n0 02:00:00:00:00:02 192.168.1.11 * *\n"},
		{"ambiguous MAC", live + "0 02:00:00:00:00:01 192.168.1.12 * *\n"},
		{"guest took old IP", live + "0 02:00:00:00:00:03 192.168.1.1 * *\n"},
		{"guest conflicts with new IP", live + "0 02:00:00:00:00:03 192.168.1.11 * *\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			write(t, h.leases, tc.leases)
			defer write(t, h.leases, live)
			in := req
			if tc.name == "new owner" || tc.name == "lost lease" {
				in.Current, _ = compile()
			}
			call(t, h, "verify-rebind", encode(t, in), false)
		})
	}
	t.Run("changed rules with matching hash", func(t *testing.T) {
		tampered := bytes.Replace(old, []byte("MATCH,DIRECT"), []byte("MATCH,REJECT"), 1)
		if bytes.Equal(old, tampered) {
			t.Fatal("fixture missing default rule")
		}
		in := req
		in.Previous = store.Digest(tampered)
		write(t, filepath.Join(h.artifacts, in.Previous+".json"), string(tampered))
		call(t, h, "verify-rebind", encode(t, in), false)
	})
	for _, tc := range []struct {
		name    string
		replace func() error
	}{
		{"missing old file", func() error { return os.Remove(previousPath) }},
		{"wrong file hash", func() error { return os.WriteFile(previousPath, next, 0600) }},
		{"wrong mode", func() error { return os.Chmod(previousPath, 0640) }},
		{"symlink", func() error {
			if err := os.Remove(previousPath); err != nil {
				return err
			}
			return os.Symlink(filepath.Base(previousPath)+".target", previousPath)
		}},
		{"fifo", func() error {
			if err := os.Remove(previousPath); err != nil {
				return err
			}
			return syscall.Mkfifo(previousPath, 0600)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer func() { _ = os.Remove(previousPath); write(t, previousPath, string(old)) }()
			write(t, previousPath+".target", string(old))
			if err := tc.replace(); err != nil {
				t.Fatal(err)
			}
			call(t, h, "verify-rebind", encode(t, req), false)
		})
	}
	for _, bad := range []string{strings.ToUpper(current), "../outside", strings.Repeat("0", 64), previous} {
		in := req
		in.Current = bad
		call(t, h, "verify-rebind", encode(t, in), false)
	}
	call(t, h, "verify-rebind", append([]byte(`{"path":"x",`), encode(t, req)[1:]...), false)
	call(t, h, "verify-rebind", encode(t, req), true)
}
