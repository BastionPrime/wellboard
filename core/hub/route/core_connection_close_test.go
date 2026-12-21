package route

import (
	"context"
	"encoding/json"
	"github.com/metacubex/mihomo/common/utils"
	"io"
	"net"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/metacubex/http"
	"github.com/metacubex/http/httptest"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/tunnel/statistic"
)

type closeTestConn struct {
	C.Conn
	socket net.Conn
}

func (c closeTestConn) Close() error              { return c.socket.Close() }
func (c closeTestConn) Chains() C.Chain           { return C.Chain{"DIRECT"} }
func (c closeTestConn) ProviderChains() C.Chain   { return nil }
func (c closeTestConn) RemoteDestination() string { return c.socket.RemoteAddr().String() }
func TestManagedConnectionClose(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	pair := func(visible bool) (string, net.Conn, net.Conn) {
		client, err := net.DialTimeout("tcp4", listener.Addr().String(), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		peer, err := listener.Accept()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { peer.Close() })
		client.SetDeadline(time.Now().Add(4 * time.Second))
		peer.SetDeadline(time.Now().Add(4 * time.Second))
		addr := netip.MustParseAddr("127.0.0.1")
		tracker := statistic.NewTCPTracker(closeTestConn{socket: client}, statistic.DefaultManager, &C.Metadata{SrcIP: addr, DstIP: addr, SrcPort: uint16(client.LocalAddr().(*net.TCPAddr).Port), DstPort: uint16(peer.LocalAddr().(*net.TCPAddr).Port), NetWork: C.TCP}, nil, 0, 0, false)
		t.Cleanup(func() { tracker.Close() })
		if visible {
			tracker.Info().RouteInfo = &C.RouteInfo{ID: "default", Revision: 1}
		}
		return tracker.ID(), client, peer
	}
	id, _, first := pair(true)
	other, second, peer := pair(true)
	hidden, _, _ := pair(false)
	call := func(unix bool, path, body string, want int) string {
		w := httptest.NewRecorder()
		router(false, "", "", Cors{}, unix).ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
		if w.Code != want {
			t.Fatalf("status %d, want %d", w.Code, want)
		}
		return w.Body.String()
	}
	const path = "/v0/connection-close"
	payload := func(id string) string { return `{"id":"` + id + `"}` }
	call(false, path, payload(id), 404)
	for _, body := range []string{`{}`, `{"id":""}`, payload("all"), payload("../"), payload(id) + `{}`, payload(id) + strings.Repeat(" ", 300), `{"id":"` + id + `","id":"` + other + `"}`, `{"id":"` + id + `","all":true}`} {
		call(true, path, body, 400)
	}
	call(true, path+"?all=1", payload(id), 400)
	closeOne := func(id string, want bool) {
		var got struct {
			ID     string
			Closed *bool
		}
		if json.Unmarshal([]byte(call(true, path, payload(id), 200)), &got) != nil || got.ID != id || got.Closed == nil || *got.Closed != want {
			t.Fatal("wrong result")
		}
	}
	closeOne(hidden, false)
	if statistic.DefaultManager.Get(hidden) == nil {
		t.Fatal("hidden flow affected")
	}
	closeOne(id, true)
	var buf [1]byte
	if n, e := first.Read(buf[:]); n != 0 || e != io.EOF {
		t.Fatalf("peer did not observe close: %v", e)
	}
	closeOne(id, false)
	if _, err := second.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(peer, buf[:]); err != nil || buf[0] != 'x' || statistic.DefaultManager.Get(other) == nil {
		t.Fatal("second flow interrupted", err)
	}
}

type delayedCloseTracker struct {
	statistic.Tracker
	info             *statistic.TrackerInfo
	entered, release chan struct{}
	calls            atomic.Int32
}

func (t *delayedCloseTracker) ID() string                   { return t.info.UUID.String() }
func (t *delayedCloseTracker) Info() *statistic.TrackerInfo { return t.info }
func (t *delayedCloseTracker) Close() error {
	if t.calls.Add(1) == 1 {
		close(t.entered)
		<-t.release
	}
	return io.ErrClosedPipe
}
func TestManagedCloseOverlap(t *testing.T) {
	addr := netip.MustParseAddr("127.0.0.1")
	tracker := &delayedCloseTracker{info: &statistic.TrackerInfo{UUID: utils.NewUUIDV4(), RouteInfo: &C.RouteInfo{ID: "default", Revision: 1}, Chain: C.Chain{"DIRECT"}, Metadata: &C.Metadata{SrcIP: addr, DstIP: addr, SrcPort: 2222, DstPort: 3333, NetWork: C.TCP}}, entered: make(chan struct{}), release: make(chan struct{})}
	statistic.DefaultManager.Join(tracker)
	defer statistic.DefaultManager.Leave(tracker)
	call := func(ctx context.Context) int {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v0/connection-close", strings.NewReader(`{"id":"`+tracker.ID()+`"}`))
		closeManagedConnection(w, req.WithContext(ctx))
		return w.Code
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if call(ctx) != 408 || tracker.calls.Load() != 0 {
		t.Fatal("cancelled request closed tracker")
	}
	done := make(chan int, 1)
	go func() { done <- call(context.Background()) }()
	select {
	case <-tracker.entered:
	case <-time.After(time.Second):
		close(tracker.release)
		t.Fatal("not called")
	}
	second := call(context.Background())
	close(tracker.release)
	if first := <-done; first != 500 || second != 409 || tracker.calls.Load() != 1 {
		t.Fatalf("first=%d second=%d calls=%d", first, second, tracker.calls.Load())
	}
}
