package remnawave

import (
	"context"
	"errors"
	"github.com/wellboard/wellboard/internal/subscription"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLookup(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Authorization") != "" {
			t.Error("unexpected authorization")
		}
		switch r.URL.Path {
		case "/api/sub/test/info":
			io.WriteString(w, `{"response":{"isFound":true,"user":{"status":"DISABLED"}}}`)
		case "/api/sub/limit/info":
			w.WriteHeader(429)
		default:
			w.WriteHeader(500)
		}
	}))
	defer srv.Close()
	c := Client{srv.URL, srv.Client().Transport}
	if _, e := c.Lookup(context.Background(), "test"); e != subscription.ErrRevoked {
		t.Fatal(e)
	}
	var limit RateLimit
	if _, e := c.Lookup(context.Background(), "limit"); !errors.As(e, &limit) {
		t.Fatal(e)
	}
}
