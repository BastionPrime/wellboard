package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestManualInspectCLI(t *testing.T) {
	const op = "migrate-manual-inspect"
	for _, tc := range []struct {
		args []string
		code string
	}{
		{[]string{op}, "invalid"}, {[]string{op, "private-dir", "--install"}, "invalid"}, {[]string{op, "private-dir"}, "rollback_kit_invalid"},
	} {
		in := strings.NewReader("should-not-read")
		var out bytes.Buffer
		if Run(tc.args, in, &out, "/nonexistent") != 1 || !strings.Contains(out.String(), `"code":"`+tc.code+`"`) || strings.Contains(out.String(), "private-dir") || in.Len() != len("should-not-read") {
			t.Fatal(out.String())
		}
	}
}

func TestManualBackupCLI(t *testing.T) {
	for _, op := range []string{"migrate-manual-uci-backup", "migrate-manual-uci-verify", "migrate-manual-data-backup", "migrate-manual-data-verify"} {
		for _, tc := range []struct {
			args []string
			code string
		}{
			{[]string{op}, "invalid"}, {[]string{op, "private-dir", "key-dir", "--install"}, "invalid"}, {[]string{op, "private-dir", "key-dir"}, "snapshot_failed"},
		} {
			in := strings.NewReader("should-not-read")
			var out bytes.Buffer
			if Run(tc.args, in, &out, "/nonexistent") != 1 || !strings.Contains(out.String(), `"code":"`+tc.code+`"`) || strings.Contains(out.String(), "private-dir") || in.Len() != len("should-not-read") {
				t.Fatal(out.String())
			}
		}
	}
}

func TestManualOfflineCLI(t *testing.T) {
	const op = "migrate-manual-restore-offline"
	for _, tc := range []struct {
		args []string
		code string
	}{
		{[]string{op}, "invalid"}, {[]string{op, "private-dir", "key-dir", "/tmp/wb-restore-example", "--install"}, "invalid"}, {[]string{op, "/root/wb-archive", "/root/wb-key", "/etc/config"}, "snapshot_failed"},
	} {
		in := strings.NewReader("should-not-read")
		var out bytes.Buffer
		if Run(tc.args, in, &out, "/nonexistent") != 1 || !strings.Contains(out.String(), `"code":"`+tc.code+`"`) || strings.Contains(out.String(), "/etc/config") || in.Len() != len("should-not-read") {
			t.Fatal(out.String())
		}
	}
}
