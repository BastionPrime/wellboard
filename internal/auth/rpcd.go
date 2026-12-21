package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/wellboard/wellboard/internal/model"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

var sidPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

func ValidSID(s string) bool { return sidPattern.MatchString(s) && s != strings.Repeat("0", 32) }

// RPCD never caches grants. uhttpd supplies ubus_rpc_session from the JSON-RPC session.
type RPCD struct{}

var localRPC = &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 2}, Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (RPCD) Allowed(ctx context.Context, sid, method string) bool {
	return allowedObject(ctx, sid, "wellboard", method)
}

func (r RPCD) AllowedSetup(ctx context.Context, sid, method string) bool {
	if method == "vpn_on" && !allowedObject(ctx, sid, "wellboard.setup", "vpn_off") {
		return false
	}
	if method == "vpn_off" || method == "vpn_on" {
		return allowedObject(ctx, sid, "wellboard.setup", method) && r.Allowed(ctx, sid, "config.apply") && allowedObject(ctx, sid, "wellboard.setup", "status")
	}
	if method != "preview" && method != "create" {
		return false
	}
	return allowedObject(ctx, sid, "wellboard.setup", method) && r.Allowed(ctx, sid, "config.save")
}

func allowedObject(ctx context.Context, sid, object, method string) bool {
	if !ValidSID(sid) {
		return false
	}
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "call", "params": []any{sid, "session", "access", map[string]string{"scope": "ubus", "object": object, "function": method}}})
	req, err := http.NewRequestWithContext(ctx, "POST", DefaultUbusURL, bytes.NewReader(body))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := localRPC.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return false
	}
	var out struct {
		ID      int               `json:"id"`
		JSONRPC string            `json:"jsonrpc"`
		Result  []json.RawMessage `json:"result"`
		Error   any               `json:"error"`
	}
	var grant struct {
		Access bool `json:"access"`
	}
	b, e := io.ReadAll(io.LimitReader(res.Body, 4097))
	return e == nil && len(b) <= 4096 && model.StrictJSON(b, &out) && out.ID == 1 && out.JSONRPC == "2.0" && out.Error == nil && len(out.Result) == 2 && string(out.Result[0]) == "0" && json.Unmarshal(out.Result[1], &grant) == nil && grant.Access
}
