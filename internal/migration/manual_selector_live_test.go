package migration

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestManualSelectorLocalOnly(t *testing.T) {
	for _, addr := range []string{"", "0.0.0.0:0", "localhost:-1", "example.org:9090", "192.0.2.18:8080", "[2001:db8::1]:9090", "https://localhost:9000", "127.0.0.1:65536", "[::ffff:127.0.0.1]:2222", "[fe80::a%lo]:8080"} {
		if _, ok := selectorEndpoint(addr); ok {
			t.Fatal("unsafe endpoint accepted")
		}
	}
	for _, addr := range []string{"127.0.0.1:1234", ":1234", "0.0.0.0:1234", "localhost:1234", "[::]:1234", "[::1]:1234"} {
		if a, ok := selectorEndpoint(addr); !ok || !a.Addr().IsLoopback() || a.Port() != 1234 {
			t.Fatal("invalid loopback mapping")
		}
	}
	for _, raw := range []string{"", "zzxxccvv:1234", "00000000:xyz1", "000000:0123"} {
		if _, ok := procSelectorAddr(raw); ok {
			t.Fatal("invalid proc record")
		}
	}
	if binary.NativeEndian.Uint16([]byte{1, 0}) == 1 {
		for _, text := range []string{"0100007F:1F90", "0000000000000000FFFF00000100007F:1F90"} {
			if a, ok := procSelectorAddr(text); !ok || a.String() != "127.0.0.1:8080" {
				t.Fatal("proc address mismatch")
			}
		}
	}
	if _, err := pinSelectorProcess(os.Getpid()); err == nil {
		t.Fatal("test binary identified as Nikki")
	}
}

func TestManualSelectorResponse(t *testing.T) {
	const row = `{"name":"Pool","all":["One","Two"],"type":"Selector","now":"Two","testUrl":"","extra":null}`
	const body = `{"proxies":[` + row + `]}`
	for _, bad := range []string{body + "{}", `{"proxies":[],"proxies":[` + row + `]}`, `{"proxies":[` + row + `,` + row + `]}`, strings.Replace(body, `"now":"Two"`, `"now":"One","now":"Two"`, 1), strings.Replace(body, "Selector", "URLTest", 1), strings.Replace(body, `"now":"Two"`, `"now":"unknown"`, 1), strings.Replace(body, `"all":["One","Two"]`, `"all":["Two","Two"]`, 1), strings.Replace(body, "Pool", "Foreign", 1)} {
		if got, err := decodeSelectorGroups([]byte(bad), []string{"Pool"}); err == nil || len(got) != 0 {
			t.Fatal("ambiguous selection accepted")
		}
	}
	for _, value := range []string{"false", "true", `"true"`, "null", "1"} {
		data := strings.Replace(body, `"extra":null`, `"udp":`+value, 1)
		got, err := decodeSelectorGroups([]byte(data), []string{"Pool"})
		valid := value == "true" || value == "false"
		if (err == nil) != valid || valid && (len(got) != 1 || !got[0].udpKnown || got[0].udp != (value == "true")) {
			t.Fatal("incorrect UDP evidence")
		}
	}
	got, err := decodeSelectorGroups([]byte(body), []string{"Pool"})
	if err != nil || len(got) != 1 || got[0].now != "Two" || got[0].name != "Pool" || len(got[0].all) != 2 || got[0].all[0] != "One" {
		t.Fatal("incorrect selection read")
	}
}

func TestManualSelectorVerifiedConnection(t *testing.T) {
	const body = `{"proxies":[{"name":"Pool","type":"Selector","all":["A","B"],"now":"B"}]}`
	for _, mode := range []string{"ok", "wrong_peer", "peer_changed", "stale_connection", "no_challenge", "redirect", "denied", "empty_secret", "oversize"} {
		t.Run(mode, func(t *testing.T) {
			var calls, authenticated atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.URL.Path != "/group" || r.URL.RawQuery != "" || r.Method != "GET" {
					t.Error("unexpected request")
					w.WriteHeader(400)
					return
				}
				if r.Header.Get("Authorization") == "" {
					if mode == "no_challenge" {
						w.WriteHeader(200)
						return
					}
					if mode == "redirect" {
						w.Header().Set("Location", "/other")
						w.WriteHeader(302)
						return
					}
					w.WriteHeader(401)
					return
				}
				authenticated.Add(1)
				if r.Header.Get("Authorization") != "Bearer synthetic" || mode == "denied" {
					w.WriteHeader(401)
					return
				}
				if mode == "oversize" {
					w.Header().Set("Content-Length", "4194305")
					w.WriteHeader(200)
					return
				}
				fmt.Fprint(w, body)
			}))
			defer srv.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			var first net.Conn
			verifications := 0
			verify := func(ctx context.Context, c net.Conn) bool {
				verifications++
				if first == nil {
					first = c
				} else if c != first {
					t.Error("changed socket")
					return false
				}
				if mode == "wrong_peer" || mode == "peer_changed" && verifications == 2 || mode == "stale_connection" && verifications == 3 {
					return false
				}
				if mode == "ok" && os.Geteuid() == 0 {
					remote := c.RemoteAddr().(*net.TCPAddr).AddrPort()
					local := c.LocalAddr().(*net.TCPAddr).AddrPort()
					for j := 0; j < 20; j++ {
						inode, err := selectorPeerInode(remote, local)
						if err != nil {
							return false
						}
						if inode != "" {
							return ownsSelectorSocket(os.Getpid(), inode) && !ownsSelectorSocket(-1, inode)
						}
						time.Sleep(time.Millisecond)
					}
					return false
				}
				return true
			}
			token := "synthetic"
			if mode == "empty_secret" {
				token = ""
			}
			data, reason := readSelectorGroups(ctx, netip.MustParseAddrPort(srv.Listener.Addr().String()), token, verify)
			if mode == "ok" {
				if reason != "" || string(data) != body || calls.Load() != 2 || authenticated.Load() != 1 || verifications != 3 {
					t.Fatalf("valid controller rejected: %s", reason)
				}
			} else if reason == "" || len(data) != 0 {
				t.Fatal("unsafe response accepted")
			}
			if (mode == "wrong_peer" || mode == "peer_changed" || mode == "no_challenge" || mode == "redirect" || mode == "empty_secret") && authenticated.Load() != 0 {
				t.Fatal("credential sent before verification")
			}
		})
	}
}
