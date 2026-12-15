package remnawave

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/wellboard/wellboard/internal/subscription"
	"github.com/wellboard/wellboard/internal/subscription/testfixtures"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLookup(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Authorization") != "" {
			t.Error("unexpected authorization")
		}
		switch r.URL.Path {
		case "/api/sub/test/info":
			io.WriteString(w, `{"response":{"isFound":true,"user":{"userStatus":"DISABLED"}}}`)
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

func TestPublicContract(t *testing.T) {
	srv := httptest.NewTLSServer(testfixtures.NewMux())
	defer srv.Close()
	c := Client{srv.URL, srv.Client().Transport}
	got, e := c.Lookup(context.Background(), "sample")
	if e != nil || got.Status != "ACTIVE" || got.UsedTrafficBytes != 9007199254740993 || got.TrafficLimitBytes != 0 || got.ExpireAt.Year() != 2099 {
		t.Fatal(got, e)
	}
	b, _ := json.Marshal(got)
	if strings.Contains(string(b), "secret") {
		t.Fatal("private payload")
	}
	for id, want := range map[string]error{"missing": subscription.ErrRemoved, "expired": subscription.ErrExpired, "bad": ErrTemporary, "unknown": subscription.ErrNotFound, "deny": subscription.ErrForbidden, "gone": subscription.ErrRemoved, "broken": ErrTemporary} {
		if _, err := c.Lookup(context.Background(), id); !errors.Is(err, want) {
			t.Errorf("%s: %v", id, err)
		}
	}
}
