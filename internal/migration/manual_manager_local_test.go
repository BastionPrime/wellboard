package migration

import (
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestManualManagerTable(t *testing.T) {
	const header = " sl local_address rem_address st tx_queue rx_queue tr tm->when retrnsmt uid timeout inode\n"
	row := func(addr, state, uid, inode string) string {
		return "  0: " + addr + " 00000000:0000 " + state + " 00000000:00000000 00:00000000 00000000 " + uid + " 0 " + inode + " 1\n"
	}
	loop := fmt.Sprintf("%08X", binary.NativeEndian.Uint32([]byte{127, 0, 0, 1}))
	good := row(loop+":1F9A", "0A", "0", "25")
	other := row("00000000:0050", "0A", "0", "39")
	v6 := strings.Repeat("0", 32)
	for _, tc := range []struct {
		name, ipv4, ipv6 string
		ok               bool
	}{
		{"single", good, "", true},
		{"unrelated", other + good, row(v6+":0050", "0A", "0", "39"), true},
		{"connection", good + row(loop+":1F9A", "01", "0", "26"), "", true},
		{"no listener", other, "", false},
		{"wildcard", row("00000000:1F9A", "0A", "0", "25"), "", false},
		{"other address", row("10101010:1F9A", "0A", "0", "25"), "", false},
		{"other port", row(loop+":1F9B", "0A", "0", "25"), "", false},
		{"wrong uid", row(loop+":1F9A", "0A", "1", "25"), "", false},
		{"wrong process", row(loop+":1F9A", "0A", "0", "39"), "", false},
		{"second owner", good + row("00000000:1F9A", "0A", "0", "39"), "", false},
		{"extra owned", good + row(loop+":1F9B", "0A", "0", "26"), "", false},
		{"duplicate", good + good, "", false},
		{"IPv6 wildcard", good, row(v6+":1F9A", "0A", "0", "39"), false},
		{"IPv6 owned", good, row(v6+":1F9B", "0A", "0", "26"), false},
		{"wrong family", good, good, false},
		{"short line", good + "0: truncated\n", "", false},
		{"bad state", good + row(loop+":1F9A", "ZZ", "0", "39"), "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var inode string
			owned := map[string]bool{"25": true, "26": true}
			ok := managerTable(strings.NewReader(header+tc.ipv4), false, owned, &inode) &&
				managerTable(strings.NewReader(header+tc.ipv6), true, owned, &inode) && inode == "25"
			if tc.ok != ok {
				t.Fatalf("listener accepted=%t", ok)
			}
		})
	}
	for _, data := range []string{"", "malformed\n", header + strings.Repeat("a", 65537)} {
		if managerTable(strings.NewReader(data), false, nil, new(string)) {
			t.Fatal("accepted unreadable table")
		}
	}
}

func TestManualManagerSocketOwner(t *testing.T) {
	if os.Getenv("WB_TEST_LOCAL_MANAGER_FD") == "1" {
		_, _ = io.Copy(io.Discard, os.Stdin)
		return
	}
	if os.Geteuid() != 0 {
		t.Skip("requires root-owned test socket")
	}
	listen := func(addr string) *os.File {
		t.Helper()
		ln, err := net.Listen("tcp4", addr)
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		f, err := ln.(*net.TCPListener).File()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		return f
	}
	owner := func(files ...*os.File) int {
		t.Helper()
		cmd := exec.Command(os.Args[0], "-test.run=^TestManualManagerSocketOwner$")
		cmd.Env = append(os.Environ(), "WB_TEST_LOCAL_MANAGER_FD=1")
		cmd.ExtraFiles = files
		in, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			in.Close()
			if err := cmd.Wait(); err != nil {
				t.Error(err)
			}
		})
		return cmd.Process.Pid
	}
	primary := listen(legacyManagerLocal)
	pid := owner(primary)
	inode := managerLocalSocket(pid)
	if inode == "" || !ownsSelectorSocket(pid, inode) || pinLocalManager(pid) != nil {
		t.Fatal("wrong socket or identified a test process as Manager")
	}
	if managerLocalSocket(owner()) != "" || managerLocalSocket(owner(primary, listen("127.0.0.1:0"))) != "" {
		t.Fatal("accepted foreign or additional listener")
	}
	if (&managerListener{pid: pid, inode: "0"}).valid() || (*managerListener)(nil).valid() {
		t.Fatal("accepted stale listener")
	}
}
