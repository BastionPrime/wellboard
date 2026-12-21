package coreclient

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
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
		case "/v0/connections":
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

func TestRejectedStatus(t *testing.T) {
	for _, code := range []int{400, 422} {
		path := filepath.Join(t.TempDir(), "core.sock")
		l, err := net.Listen("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		srv := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "private", code) })}
		go srv.Serve(l)
		err = New(path).ApplyManifest(context.Background(), []byte(`{}`))
		srv.Close()
		var e *HTTPError
		if !errors.As(err, &e) || e.StatusCode != code || strings.Contains(err.Error(), "private") {
			t.Fatal(err)
		}
	}
}
