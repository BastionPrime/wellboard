package route

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/metacubex/mihomo/adapter"
	"github.com/metacubex/mihomo/adapter/outbound"
	"github.com/metacubex/mihomo/component/ca"
	ss "github.com/metacubex/mihomo/transport/shadowsocks/core"
	"github.com/metacubex/mihomo/transport/socks5"
)

func TestProbeTunnel104(t *testing.T) {
	var calls, code atomic.Int32
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "example.com" || r.URL.Path != "/generate_204" || r.Method != "GET" {
			t.Error("unexpected destination")
			w.WriteHeader(400)
			return
		}
		calls.Add(1)
		w.WriteHeader(int(code.Load()))
	}))
	defer target.Close()
	if err := ca.AddCertificate(string(target.Certificate().Raw)); err != nil {
		t.Fatal(err)
	}
	defer ca.ResetCertificate()
	cipher, err := ss.PickCipher("aes-128-gcm", nil, "test-only")
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	proxy, err := outbound.NewShadowSocks(outbound.ShadowSocksOption{Name: "exit", Server: "127.0.0.1", Port: l.Addr().(*net.TCPAddr).Port, Cipher: "aes-128-gcm", Password: "test-only"})
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	p := adapter.NewProxy(proxy)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	for _, status := range []int32{204, 503, 302, 0, 204} {
		code.Store(status)
		done := make(chan error, 1)
		go func() {
			raw, e := l.Accept()
			if e != nil {
				done <- e
				return
			}
			defer raw.Close()
			raw.SetDeadline(time.Now().Add(2 * time.Second))
			if status == 0 {
				done <- nil
				return
			}
			conn := cipher.StreamConn(raw)
			addr, e := socks5.ReadAddr0(conn)
			if e != nil {
				done <- e
				return
			}
			if addr.String() != "example.com:443" {
				t.Error("wrong tunnel destination")
				done <- io.ErrUnexpectedEOF
				return
			}
			upstream, e := net.DialTimeout("tcp", target.Listener.Addr().String(), time.Second)
			if e != nil {
				done <- e
				return
			}
			defer upstream.Close()
			upstream.SetDeadline(time.Now().Add(2 * time.Second))
			go io.Copy(upstream, conn)
			io.Copy(conn, upstream)
			done <- nil
		}()
		ok := probePrimary(ctx, p, "example.com")
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		if ok != (status == 204) {
			t.Fatal(status, ok)
		}
	}
	if calls.Load() != 4 {
		t.Fatal("wrong request count", calls.Load())
	}
}

func TestProbeNoDirect104(t *testing.T) {
	s := newInstallSocket(t)
	res, err := s.client.Post("http://core/v0/probe", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 503 {
		t.Fatal(res.StatusCode)
	}
}
