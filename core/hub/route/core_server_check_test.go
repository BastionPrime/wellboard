package route

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/metacubex/http"
	"github.com/metacubex/http/httptest"
	"github.com/metacubex/mihomo/config"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/hub/executor"
	"github.com/metacubex/mihomo/tunnel"
)

func TestManagedServerCheck(t *testing.T) {
	s := newInstallSocket(t)
	artifact := func(rev uint64) (config.CoreConfig, []byte) {
		data := []byte(`{"rules":["MATCH,primary"],"wellboard-routes":[{"rule_id":"default","primary_server":"primary","fallback":["reserve","expired","DIRECT"]}],"bindings":{"primary":{"wan":"AUTO"},"reserve":{"wan":"AUTO"},"expired":{"wan":"AUTO","expires_at":1},"unused":{"wan":"AUTO"}},"proxies":[
		{"name":"primary","type":"ss","server":"192.0.2.1","port":443,"cipher":"aes-128-gcm","password":"test-only"},
		{"name":"reserve","type":"ss","server":"192.0.2.2","port":443,"cipher":"aes-128-gcm","password":"test-only"},
		{"name":"expired","type":"ss","server":"192.0.2.3","port":443,"cipher":"aes-128-gcm","password":"test-only"},
		{"name":"unused","type":"ss","server":"192.0.2.4","port":443,"cipher":"aes-128-gcm","password":"test-only"}]}`)
		return config.CoreConfig{ProfileID: "test", Revision: rev, ConfigRef: "manual", SHA256: fmt.Sprintf("%x", sha256.Sum256(data)), RuleIDs: []string{"default"}, SocketRef: "core"}, data
	}
	m, artifactBody := artifact(s.base.Revision + 1)
	if !executor.ApplyManifest(m, artifactBody) {
		t.Fatal("load fixture")
	}
	id := identityOf(m)
	body := func(name string) string {
		b, err := json.Marshal(serverCheckRequest{name, id})
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	const path = "/v0/server-check"
	call := func(path, body string, probe func(context.Context, C.Proxy, string) bool) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		serveServerCheck(w, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)), probe)
		return w
	}
	never := func(context.Context, C.Proxy, string) bool { t.Error("unexpected probe"); return false }
	for _, name := range []string{"DIRECT", "REJECT", "expired", "unknown", "unused"} {
		if w := call(path, body(name), never); w.Code != 404 || w.Body.Len() != 0 {
			t.Fatal(name, w.Code)
		}
	}
	for _, bad := range []string{`null`, body("primary") + ` {}`, strings.Replace(body("primary"), `"id":`, `"ID":`, 1),
		`{"id":"primary",` + body("primary")[1:], `{"url":"https://invalid",` + body("primary")[1:],
		`{"path":"/tmp/test",` + body("primary")[1:], strings.Replace(body("primary"), `"primary"`, `null`, 1), body("primary") + strings.Repeat(" ", 512)} {
		if w := call(path, bad, never); w.Code != 400 || w.Body.Len() != 0 {
			t.Fatal(w.Code)
		}
	}
	if w := call(path+"?", body("primary"), never); w.Code != 400 {
		t.Fatal(w.Code)
	}
	if w := call(path, strings.Replace(body("primary"), id.SHA256, strings.Repeat("0", 64), 1), never); w.Code != 409 {
		t.Fatal(w.Code)
	}
	for _, name := range []string{"primary", "reserve"} {
		var hosts []string
		w := call(path, body(name), func(ctx context.Context, p C.Proxy, host string) bool {
			if p != tunnel.Proxies()[name] {
				t.Error("wrong proxy", p.Name())
			}
			if d, ok := ctx.Deadline(); !ok || time.Until(d) > 3*time.Second {
				t.Error("invalid attempt deadline")
			}
			hosts = append(hosts, host)
			return len(hosts) == 2
		})
		var got struct {
			serverCheckRequest
			Delay int `json:"delay_ms"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.serverCheckRequest != (serverCheckRequest{name, id}) || got.Delay < 1 || got.Delay > 5000 || strings.Join(hosts, ",") != "www.gstatic.com,cp.cloudflare.com" {
			t.Fatalf("bad reply: %d %s", w.Code, w.Body)
		}
	}
	rule := tunnel.Rules()[0].(*C.CompiledRule)
	rule.SetDisabled(true)
	if w := call(path, body("reserve"), never); w.Code != 404 {
		t.Fatal(w.Code)
	}
	rule.SetDisabled(false)
	if w := call(path, body("reserve"), func(context.Context, C.Proxy, string) bool { return false }); w.Code != 503 || w.Body.Len() != 0 {
		t.Fatal(w.Code)
	}
	var finish func()
	w := call(path, body("reserve"), func(context.Context, C.Proxy, string) bool { finish = registerInstall(id); return true })
	if finish == nil {
		t.Fatal("probe did not run")
	}
	if w.Code != 503 || w.Body.Len() != 0 {
		t.Error(w.Code)
	}
	if w := call(path, body("reserve"), never); w.Code != 409 {
		t.Error(w.Code)
	}
	finish()

	// Hold both slots in actual requests; a third must not call the probe.
	entered, release, done := make(chan struct{}, 2), make(chan struct{}), make(chan int, 2)
	for i := 0; i < 2; i++ {
		go func() {
			w := call(path, body("reserve"), func(ctx context.Context, _ C.Proxy, _ string) bool {
				entered <- struct{}{}
				select {
				case <-release:
					return true
				case <-ctx.Done():
					return false
				}
			})
			done <- w.Code
		}()
	}
	for i := 0; i < 2; i++ {
		select {
		case <-entered:
		case <-time.After(time.Second):
			t.Error("slot did not start")
		}
	}
	if w := call(path, body("reserve"), never); w.Code != 429 || w.Body.Len() != 0 {
		t.Error(w.Code)
	}
	close(release)
	for i := 0; i < 2; i++ {
		if code := <-done; code != 200 {
			t.Error(code)
		}
	}

	w = call(path, body("reserve"), func(context.Context, C.Proxy, string) bool {
		next, b := artifact(m.Revision + 1)
		if !executor.ApplyManifest(next, b) {
			t.Error("replacement failed")
		}
		return true
	})
	if w.Code != 503 || w.Body.Len() != 0 {
		t.Fatal(w.Code)
	}
}

func TestServerCheckUnixOnly(t *testing.T) {
	for _, unix := range []bool{false, true} {
		w := httptest.NewRecorder()
		router(false, "", "", Cors{}, unix).ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v0/server-check", strings.NewReader("{}")))
		want := 404
		if unix {
			want = 400
		}
		if w.Code != want {
			t.Fatal(unix, w.Code)
		}
	}
}
