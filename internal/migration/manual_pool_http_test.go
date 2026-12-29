package migration

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"testing"
	"time"
)

func TestChangePoolSelection(t *testing.T) {
	const ok = "HTTP/1.1 204 No Content\r\n\r\n"
	const snapshot = `{"proxies":[]}`
	for _, tc := range []struct {
		name, restore, reply string
		failPeer             int
		attempt, ack         bool
	}{
		{"auto", "", ok, 0, true, true},
		{"restore", "Узел 1", ok, 0, true, true},
		{"deny", "", ok, 0, false, false},
		{"challenge", "", ok, 0, false, false},
		{"auth", "", ok, 0, false, false},
		{"before_secret", "", ok, 2, false, false},
		{"before_write", "", ok, 4, false, false},
		{"after_write", "", ok, 5, true, false},
		{"lost", "", "", 0, true, false},
		{"redirect", "", "HTTP/1.1 302 Found\r\nLocation: /group\r\n\r\n", 0, true, false},
		{"body", "", "HTTP/1.1 204 No Content\r\nContent-Length: 1\r\n\r\nx", 0, true, false},
		{"chunked", "", "HTTP/1.1 204 No Content\r\nTransfer-Encoding: chunked\r\n\r\n", 0, true, false},
		{"length", "", "HTTP/1.1 204 No Content\r\nContent-Length: 1\r\n\r\n", 0, true, false},
		{"close", "", "HTTP/1.1 204 No Content\r\nConnection: close\r\n\r\n", 0, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Fatal("listen")
			}
			defer ln.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			end, _ := ctx.Deadline()
			ln.SetDeadline(end)
			done := make(chan bool, 1)
			go func() {
				valid := false
				defer func() { done <- valid }()
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				defer conn.Close()
				conn.SetDeadline(end)
				r := bufio.NewReader(conn)
				count := 2
				if tc.name == "challenge" || tc.failPeer == 2 {
					count = 1
				} else if tc.attempt {
					count = 3
				}
				for i := 0; i < count; i++ {
					req, err := http.ReadRequest(r)
					if err != nil || req.Host != ln.Addr().String() {
						return
					}
					body, err := io.ReadAll(io.LimitReader(req.Body, 1024))
					if err != nil || req.Body.Close() != nil {
						return
					}
					auth := "Bearer fixture"
					if i == 0 {
						auth = ""
					}
					if req.Header.Get("Authorization") != auth {
						return
					}
					reply := tc.reply
					if i < 2 {
						if req.Method != "GET" || req.RequestURI != "/group" || len(body) != 0 {
							return
						}
						reply = "HTTP/1.1 401 Unauthorized\r\nContent-Length: 0\r\n\r\n"
						if i == 1 && tc.name != "auth" || tc.name == "challenge" {
							reply = "HTTP/1.1 200 OK\r\nContent-Length: 14\r\n\r\n" + snapshot
						}
					} else {
						if req.RequestURI != "/proxies/%D0%93%20A" {
							return
						}
						if tc.restore == "" {
							if req.Method != "DELETE" || len(body) != 0 {
								return
							}
						} else if req.Method != "PUT" || req.Header.Get("Content-Type") != "application/json" || string(body) != `{"name":"Узел 1"}` {
							return
						}
						if reply == "" {
							valid = true
							return
						}
					}
					if _, err := io.WriteString(conn, reply); err != nil {
						return
					}
				}
				_, err = r.ReadByte()
				valid = err == io.EOF
			}()
			var socket net.Conn
			checks := 0
			verify := func(_ context.Context, conn net.Conn) bool {
				checks++
				if socket == nil {
					socket = conn
				}
				return socket == conn && checks != tc.failPeer
			}
			var seen []byte
			attempt, ack := changePoolSelection(ctx, ln.Addr().(*net.TCPAddr).AddrPort(), "fixture", verify, "Г A", tc.restore, func(body []byte) bool {
				seen = body
				return string(body) == snapshot && tc.name != "deny"
			})
			if !<-done || attempt != tc.attempt || ack != tc.ack || (tc.name == "deny" && len(seen) == 0) {
				t.Fatal("unexpected exchange or outcome")
			}
			for _, b := range seen {
				if b != 0 {
					t.Fatal("snapshot retained")
				}
			}
		})
	}
}

func TestPoolSelectionNames(t *testing.T) {
	if !validPoolMember("Узел 1/2 50%") || validPoolMember("bad\nname") {
		t.Fatal("member validation must match the JSON body, not the URL path")
	}
	for _, name := range []string{"", ".", "..", "a/b", `a\b`, "%2F", "a\x00", "a\n", "a\u0085", "\xff"} {
		if validPoolSelectionName(name) {
			t.Fatal("ambiguous name accepted")
		}
	}
}
