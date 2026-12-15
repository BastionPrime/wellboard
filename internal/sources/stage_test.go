package sources

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

func TestStage(t *testing.T) {
	var buf bytes.Buffer
	g := gzip.NewWriter(&buf)
	g.Write([]byte("abc"))
	g.Close()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") == "v1" {
			w.WriteHeader(304)
			return
		}
		w.Header().Set("ETag", "v1")
		w.Write(buf.Bytes())
	}))
	defer srv.Close()
	l := Loader{t.TempDir(), srv.Client().Transport, func(ctx context.Context, format, path string) error {
		b, e := os.ReadFile(path)
		if string(b) != "abc" {
			t.Fatal("wrong data")
		}
		return e
	}}
	s := Source{URL: srv.URL, Format: "test", Gzip: true, MaxDownload: 128, MaxExpanded: 3, SHA256: "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"}
	ctx := context.Background()
	v, e := l.Stage(ctx, s, Version{})
	if e != nil {
		t.Fatal(e)
	}
	if w, e := l.Stage(ctx, s, v); e != nil || w.Path != v.Path {
		t.Fatal(e)
	}
	if err := os.WriteFile(v.Path, []byte("xyz"), 0600); err != nil {
		t.Fatal(err)
	}
	if w, e := l.Stage(ctx, s, v); e != ErrInvalid || w != v {
		t.Fatal("304 accepted corrupt cache")
	}
	s.URL = ""
	s.Local = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(buf.Bytes())), nil }
	s.SHA256 = "bad"
	if w, e := l.Stage(ctx, s, v); e != ErrInvalid || w != v {
		t.Fatal(e)
	}
	s.MaxExpanded = 2
	if _, e = l.Stage(ctx, s, v); e != ErrSize {
		t.Fatal(e)
	}
	files, _ := os.ReadDir(l.Dir)
	if len(files) != 1 {
		t.Fatal("candidate leaked")
	}
}
