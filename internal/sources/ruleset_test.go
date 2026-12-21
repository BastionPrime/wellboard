package sources

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestStageRuleSetHTTPS(t *testing.T) {
	const first = "payload: [Exact.invalid, '+.zone.invalid']"
	const newer = "payload: [updated.invalid]"
	const modified = "Wed, 21 Oct 2015 07:28:00 GMT"
	var mode atomic.Int32
	var count atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		tag, stamp := r.Header.Get("If-None-Match"), r.Header.Get("If-Modified-Since")
		if r.URL.Path == "/other" {
			if tag != "" || stamp != "" {
				t.Error("validators sent to another URL")
			}
			fmt.Fprint(w, newer)
			return
		}
		if r.Header.Get("Accept-Encoding") != "identity" || r.Method != "GET" {
			t.Error("unexpected request")
		}
		switch mode.Load() {
		case 0:
			w.Header().Set("ETag", `"first"`)
			w.Header().Set("Last-Modified", modified)
			fmt.Fprint(w, first)
		case 1:
			if tag != `"first"` || stamp != modified {
				t.Error("missing conditional headers")
			}
			w.WriteHeader(http.StatusNotModified)
		case 2:
			fmt.Fprint(w, "payload: [ok.invalid, 'https://private.invalid']")
		case 3:
			w.WriteHeader(http.StatusServiceUnavailable)
		case 4:
			http.Redirect(w, r, "/other", http.StatusFound)
		case 5:
			fmt.Fprint(w, strings.Repeat("a", 1025))
		case 6:
			fmt.Fprint(w, newer)
		case 7:
			w.WriteHeader(http.StatusNotModified)
		case 8:
			if tag != "" || stamp != "" {
				t.Error("validators sent after change of source identity")
			}
			fmt.Fprint(w, "payload: ['192.0.2.0/24', '2001:db8::/32']")
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	l := Loader{Dir: dir, Transport: srv.Client().Transport}
	src := Source{ID: "feed", Kind: "domain", Format: "yaml", URL: srv.URL + "/rules?key=synthetic", MaxDownload: 1024, MaxExpanded: 1024}
	ctx := context.Background()
	v, got, err := l.StageRuleSet(ctx, src, RuleSetVersion{})
	if err != nil || string(got) != "domain,exact.invalid\nsuffix,zone.invalid\n" || v.Size != int64(len(first)) || v.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(first))) {
		t.Fatal("first download", err)
	}
	raw, err := json.Marshal(v)
	if err != nil || bytes.Contains(raw, []byte("synthetic")) || bytes.Contains(raw, []byte(v.Path)) || bytes.Contains(raw, []byte(v.Origin)) || bytes.Contains(raw, []byte(modified)) {
		t.Fatal("private data in status")
	}
	mode.Store(1)
	again, data, err := l.StageRuleSet(ctx, src, v)
	if err != nil || again.Path != v.Path || again.Checked.Before(v.Checked) || !bytes.Equal(data, got) {
		t.Fatal("304", err)
	}
	checkFailure := func(loader Loader, source Source, want error) {
		t.Helper()
		before := count.Load()
		next, body, e := loader.StageRuleSet(ctx, source, v)
		if !errors.Is(e, want) || next != v || body != nil || count.Load() > before+1 {
			t.Fatal("failed update replaced version or followed redirect", e)
		}
		data, err := os.ReadFile(v.Path)
		if err != nil || string(data) != first {
			t.Fatal("old file changed")
		}
		if files, e := os.ReadDir(dir); e != nil || len(files) != 1 {
			t.Fatal("candidate leaked")
		}
	}
	for _, tc := range []struct {
		mode int32
		err  error
	}{{2, ErrInvalid}, {3, ErrDownload}, {4, ErrDownload}, {5, ErrSize}} {
		mode.Store(tc.mode)
		checkFailure(l, src, tc.err)
	}
	mode.Store(6)
	bad := src
	bad.SHA256 = strings.Repeat("0", 64)
	checkFailure(l, bad, ErrInvalid)
	bad = src
	bad.URL = "http://example.invalid/rules"
	checkFailure(l, bad, ErrInvalid)
	rejected := l
	rejected.Validate = func(context.Context, string, string) error { return ErrInvalid }
	checkFailure(rejected, src, ErrInvalid)
	mode.Store(7)
	bad = src
	bad.ID = "replacement"
	checkFailure(l, bad, ErrDownload)
	mode.Store(6)
	next, data, err := l.StageRuleSet(ctx, src, v)
	if err != nil || next.Path == v.Path || string(data) != "domain,updated.invalid\n" {
		t.Fatal("new version", err)
	}
	other := src
	other.URL = srv.URL + "/other"
	candidate, _, err := l.StageRuleSet(ctx, other, v)
	if err != nil || candidate.Origin == v.Origin {
		t.Fatal("origin change", err)
	}
	mode.Store(8)
	other = src
	other.Kind = "cidr_no_resolve"
	_, data, err = l.StageRuleSet(ctx, other, v)
	if err != nil || string(data) != "cidr_no_resolve,192.0.2.0/24\ncidr_no_resolve,2001:db8::/32\n" {
		t.Fatal("ip list", err)
	}
	mode.Store(1)
	if os.WriteFile(v.Path, []byte(strings.Replace(first, "Exact", "Wrong", 1)), 0600) != nil {
		t.Fatal("fixture")
	}
	if prior, data, e := l.StageRuleSet(ctx, src, v); !errors.Is(e, ErrInvalid) || prior != v || data != nil {
		t.Fatal("304 accepted corrupt cache")
	}
}

func TestRuleSetGzipAndCancellation(t *testing.T) {
	var payload bytes.Buffer
	g := gzip.NewWriter(&payload)
	_, _ = g.Write([]byte("payload: [" + strings.Repeat("x.invalid, ", 500) + "y.invalid]"))
	if g.Close() != nil {
		t.Fatal("gzip")
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(payload.Bytes()) }))
	defer srv.Close()
	dir := t.TempDir()
	if os.Chmod(dir, 0700) != nil {
		t.Fatal("fixture")
	}
	l := Loader{Dir: dir, Transport: srv.Client().Transport}
	s := Source{ID: "test", Format: "yaml", Kind: "domain", URL: srv.URL, MaxDownload: 1024, MaxExpanded: 1024, Gzip: true}
	old := RuleSetVersion{Version: Version{Path: filepath.Join(dir, "previous")}}
	if v, body, e := l.StageRuleSet(context.Background(), s, old); !errors.Is(e, ErrSize) || v != old || body != nil {
		t.Fatal("inflated size", e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.MaxExpanded = 8192
	l.Validate = func(context.Context, string, string) error { cancel(); return nil }
	if v, body, e := l.StageRuleSet(ctx, s, old); !errors.Is(e, context.Canceled) || v != old || body != nil {
		t.Fatal("cancellation", e)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatal("leaked stage files")
	}
}
