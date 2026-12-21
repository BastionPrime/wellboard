package coreclient

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/wellboard/wellboard/internal/model"
)

const closeFixtureID = "abcdef01-2345-4678-89ab-cdef01234567"

func closeTestClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	path := filepath.Join(t.TempDir(), "core.sock")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: handler}
	t.Cleanup(func() { _ = srv.Close(); _ = l.Close() })
	go srv.Serve(l)
	return New(path)
}

func TestCloseConnectionInvalidID(t *testing.T) {
	var calls atomic.Int32
	c := closeTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	})
	for _, id := range []string{"", strings.ToUpper(closeFixtureID), " " + closeFixtureID, closeFixtureID[:35],
		strings.ReplaceAll(closeFixtureID, "-", ""), strings.Replace(closeFixtureID, "-4678", "-5678", 1),
		strings.Replace(closeFixtureID, "-89ab", "-79ab", 1), strings.Replace(closeFixtureID, "-89ab", "-c9ab", 1),
		"g" + closeFixtureID[1:], closeFixtureID[:8] + "0" + closeFixtureID[9:]} {
		if closed, err := c.CloseConnection(context.Background(), id); closed || !errors.Is(err, model.ErrProfile) {
			t.Fatalf("invalid ID accepted: %q, closed=%t err=%v", id, closed, err)
		}
	}
	if calls.Load() != 0 {
		t.Fatal("invalid IDs sent requests")
	}
}

func TestCloseConnection(t *testing.T) {
	const id = closeFixtureID
	const prefix = `{"id":"` + id + `"`
	const yes = prefix + `,"closed":true}`
	for _, tc := range []struct {
		name   string
		status int
		body   string
		closed bool
	}{
		{"closed", 200, yes, true},
		{"already_absent", 200, `{"closed":false,"id":"` + id + `"}`, false},
		{"missing_closed", 200, prefix + `}`, false},
		{"missing_id", 200, `{"closed":false}`, false},
		{"wrong_id", 200, strings.Replace(yes, id, "abcdef01-2345-4678-a9ab-cdef01234567", 1), false},
		{"null_closed", 200, prefix + `,"closed":null}`, false},
		{"string_closed", 200, prefix + `,"closed":"false"}`, false},
		{"duplicate_id", 200, prefix + `,"id":"` + id + `","closed":true}`, false},
		{"duplicate_closed", 200, prefix + `,"closed":true,"closed":false}`, false},
		{"extra", 200, prefix + `,"closed":true,"extra":false}`, false},
		{"wrong_field_case", 200, prefix + `,"Closed":true}`, false},
		{"trailing_json", 200, yes + `{}`, false},
		{"created", 201, yes, false},
		{"no_content", 204, "", false},
		{"redirect", 307, "", false},
		{"not_found", 404, yes, false},
		{"unavailable", 503, yes, false},
		{"response_lost", 0, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			c := closeTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				body, err := io.ReadAll(r.Body)
				if err != nil || r.Method != http.MethodPost || r.URL.RequestURI() != "/v0/connection-close" ||
					r.Header.Get("Content-Type") != "application/json" || string(body) != prefix+`}` {
					t.Error("unexpected close request")
					w.WriteHeader(400)
					return
				}
				if tc.status == 0 {
					conn, _, err := w.(http.Hijacker).Hijack()
					if err != nil {
						t.Error(err)
						return
					}
					_ = conn.Close()
					return
				}
				w.Header().Set("Location", "/must-not-follow")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			})
			closed, err := c.CloseConnection(context.Background(), id)
			if closed != tc.closed || calls.Load() != 1 {
				t.Fatalf("closed=%t err=%v calls=%d", closed, err, calls.Load())
			}
			switch {
			case tc.name == "closed" || tc.name == "already_absent":
				if err != nil {
					t.Fatal(err)
				}
			case tc.status == 0:
				if err == nil {
					t.Fatal("accepted lost response")
				}
			case tc.status == 200:
				if !errors.Is(err, errConnectionCloseResponse) {
					t.Fatalf("expected invalid response error, got %v", err)
				}
			default:
				var httpErr *HTTPError
				if !errors.As(err, &httpErr) || httpErr.StatusCode != tc.status {
					t.Fatalf("wanted HTTP %d, got %v", tc.status, err)
				}
			}
		})
	}
}
