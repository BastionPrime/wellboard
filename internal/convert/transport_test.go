package convert

import (
	"encoding/base64"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

func TestTransportFields(t *testing.T) {
	const v = "vless://11111111-2222-3333-4444-555555555555@[2001:db8::1]:443?"
	vm := base64.StdEncoding.EncodeToString([]byte(`{"v":"2","ps":"vm","add":"vm.example","port":"443","id":"11111111-2222-3333-4444-555555555555","aid":"0","net":"grpc","path":"svc","tls":"tls","sni":"a.example"}`))
	for _, tc := range []struct {
		link   string
		fields map[string]any
	}{
		{v + "security=reality&pbk=key&sid=abcd&fp=firefox&sni=a.example&type=grpc&serviceName=a%2Fb#r", map[string]any{"server": "2001:db8::1", "tls": true, "client-fingerprint": "firefox", "servername": "a.example", "reality-opts.public-key": "key", "reality-opts.short-id": "abcd", "grpc-opts.grpc-service-name": "a/b"}},
		{v + "type=ws&path=%2Fa&host=a.example&ed=32&eh=X-Test#w", map[string]any{"network": "ws", "ws-opts.path": "/a", "ws-opts.headers.Host": "a.example", "ws-opts.max-early-data": 32, "ws-opts.early-data-header-name": "X-Test"}},
		{v + "type=httpupgrade&host=a.example&path=%2Fb&ed=1#h", map[string]any{"network": "httpupgrade", "ws-opts.path": "/b", "ws-opts.headers.Host": "a.example", "ws-opts.v2ray-http-upgrade-fast-open": true}},
		{v + "type=xhttp&path=%2Fc&host=a.example&mode=packet-up&extra=" + url.QueryEscape(`{"xmux":{"maxConcurrency":4},"noGRPCHeader":true}`) + "#x", map[string]any{"network": "xhttp", "xhttp-opts.path": "/c", "xhttp-opts.mode": "packet-up", "xhttp-opts.host": "a.example", "xhttp-opts.reuse-settings.max-concurrency": "4", "xhttp-opts.no-grpc-header": true}},
		{"trojan://pw@a.example:443?type=grpc&serviceName=svc&sni=b.example#t", map[string]any{"password": "pw", "sni": "b.example", "grpc-opts.grpc-service-name": "svc"}},
		{"ss://YWVzLTI1Ni1nY206cGFzc3dvcmQ=@1.2.3.4:8388#s", map[string]any{"cipher": "aes-256-gcm", "password": "password"}},
		{"vmess://" + vm, map[string]any{"network": "grpc", "grpc-opts.grpc-service-name": "svc", "servername": "a.example", "tls": true}},
		{"hy2://p%40ss@a.example:443?obfs=salamander&obfs-password=test&sni=a.example&alpn=h3#y", map[string]any{"password": "p@ss", "obfs": "salamander", "obfs-password": "test", "sni": "a.example", "alpn": []string{"h3"}}},
		{"tuic://id:pw@a.example:443?congestion_control=bbr&udp_relay_mode=native&alpn=h3&sni=a.example#u", map[string]any{"uuid": "id", "password": "pw", "congestion-controller": "bbr", "udp-relay-mode": "native", "alpn": []string{"h3"}, "sni": "a.example"}},
	} {
		ps, e := StrictLinks([]byte(tc.link))
		if e != nil {
			t.Error(e)
			continue
		}
		for path, want := range tc.fields {
			var got any = ps[0]
			for _, k := range strings.Split(path, ".") {
				m, _ := got.(map[string]any)
				got = m[k]
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("%s: %s mismatch", ps[0]["type"], path)
			}
		}
	}
}
