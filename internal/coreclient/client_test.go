package coreclient

import (
	"context"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"testing"
)

func TestController(t *testing.T) {
	path := filepath.Join(t.TempDir(), "core.sock")
	l, e := net.Listen("unix", path)
	if e != nil {
		t.Fatal(e)
	}
	srv := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/version":
			io.WriteString(w, `{"version":"test"}`)
		case "/connections":
			io.WriteString(w, `{"connections":[{"id":"1"}]}`)
		case "/configs":
			http.Redirect(w, r, "/version", 302)
		default:
			http.NotFound(w, r)
		}
	})}
	go srv.Serve(l)
	defer srv.Close()
	c := New(path)
	ctx := context.Background()
	if e = c.Health(ctx); e != nil {
		t.Fatal(e)
	}
	if got, e := c.Connections(ctx); e != nil || len(got) != 1 {
		t.Fatal(got, e)
	}
	if c.Reload(ctx, []byte("test")) == nil {
		t.Fatal("redirect followed")
	}
}
