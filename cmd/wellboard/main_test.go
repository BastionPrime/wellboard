package main

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/wellboard/wellboard/internal/api"
	"github.com/wellboard/wellboard/internal/auth"
	"github.com/wellboard/wellboard/internal/cli"
	"net"
	"path/filepath"
	"strings"
	"testing"
)

func TestRPCDListAndAnonymousCall(t *testing.T) {
	var out bytes.Buffer
	path := filepath.Join(t.TempDir(), "manager.sock")
	if cli.Run([]string{"list"}, nil, &out, path) != 0 || !strings.Contains(out.String(), `"config.apply"`) {
		t.Fatal(out.String())
	}
	out.Reset()
	l, e := net.Listen("unix", path)
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		var q cli.Call
		if json.NewDecoder(conn).Decode(&q) == nil {
			m := api.NewManager(auth.RPCD{}, nil)
			json.NewEncoder(conn).Encode(m.Call(context.Background(), q.Session, q.Method, []byte(q.Payload)))
		}
	}()
	if cli.Run([]string{"call", "status"}, strings.NewReader(`{}`), &out, path) != 0 || !strings.Contains(out.String(), `"forbidden"`) {
		t.Fatal(out.String())
	}
}
