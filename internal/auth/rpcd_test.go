package auth

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

type grantResponse string

func (g grantResponse) RoundTrip(req *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(g)))}, nil
}
func TestRPCDExpiryUnit(t *testing.T) {
	old := localRPC
	defer func() { localRPC = old }()
	for i, v := range []string{`{"jsonrpc":"2.0","id":1,"result":[0,{"access":true}]}`, `{"jsonrpc":"2.0","id":1,"result":[6]}`, `{"jsonrpc":"2.0","id":1,"result":[0,{"access":false,"access":true}]}`, `{"jsonrpc":"2.0","id":1,"result":[0,{"access":true}]} {}`} {
		localRPC = &http.Client{Transport: grantResponse(v)}
		if (RPCD{}).Allowed(context.Background(), strings.Repeat("a", 32), "status") != (i == 0) {
			t.Fatal(i)
		}
	}
}
