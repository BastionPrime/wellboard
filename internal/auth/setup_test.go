package auth

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

type setupTransport struct{ allowed map[string]bool }

func (s setupTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	var r struct {
		Params []json.RawMessage `json:"params"`
	}
	if err := json.NewDecoder(req.Body).Decode(&r); err != nil {
		return nil, err
	}
	var g struct{ Object, Function string }
	if err := json.Unmarshal(r.Params[3], &g); err != nil {
		return nil, err
	}
	body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"result":[0,{"access":%t}]}`, s.allowed[g.Object+":"+g.Function])
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
}
func TestSetupRequiresBothGrants(t *testing.T) {
	old := localRPC
	t.Cleanup(func() { localRPC = old })
	ctx := context.Background()
	sid := strings.Repeat("a", 32)
	for i := 0; i < 16; i++ {
		localRPC = &http.Client{Transport: setupTransport{map[string]bool{"wellboard.setup:vpn_on": i&1 != 0, "wellboard:config.apply": i&2 != 0, "wellboard.setup:status": i&4 != 0, "wellboard.setup:vpn_off": i&8 != 0}}}
		if (RPCD{}).AllowedSetup(ctx, sid, "vpn_on") != (i == 15) {
			t.Fatal("vpn_on", i)
		}
	}
	for i := 0; i < 8; i++ {
		localRPC = &http.Client{Transport: setupTransport{map[string]bool{"wellboard.setup:vpn_off": i&1 != 0, "wellboard:config.apply": i&2 != 0, "wellboard.setup:status": i&4 != 0, "wellboard:config.save": true}}}
		if (RPCD{}).AllowedSetup(ctx, sid, "vpn_off") != (i == 7) {
			t.Fatal("vpn_off", i)
		}
	}
	for _, op := range []string{"preview", "create"} {
		for i := 0; i < 4; i++ {
			localRPC = &http.Client{Transport: setupTransport{map[string]bool{"wellboard.setup:" + op: i&1 != 0, "wellboard:config.save": i&2 != 0}}}
			if (RPCD{}).AllowedSetup(ctx, sid, op) != (i == 3) {
				t.Fatal(op, i)
			}
			if (RPCD{}).AllowedSetup(ctx, sid, "start") {
				t.Fatal("unlisted method")
			}
		}
	}
}
