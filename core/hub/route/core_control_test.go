package route

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/metacubex/http"
	"github.com/metacubex/mihomo/config"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/hub/executor"
	"github.com/metacubex/mihomo/tunnel"
)

// The manager and the embedded Core have separate Go modules.
func TestHelperSocket(t *testing.T) {
	bin := os.Getenv("WB_HELPER_TEST_BIN")
	if bin == "" {
		t.Skip("set WB_HELPER_TEST_BIN to go test -c output for internal/profilecmd")
	}
	dir := t.TempDir()
	old := C.Path.HomeDir()
	C.SetHomeDir(dir)
	defer C.SetHomeDir(old)
	oldMode := tunnel.Mode()
	tunnel.SetMode(tunnel.Rule)
	defer tunnel.SetMode(oldMode)
	l, err := net.Listen("unix", filepath.Join(dir, "core.sock"))
	if err != nil {
		t.Fatal(err)
	}
	handler := router(false, "", "", Cors{}, true)
	var dropped, overtaken atomic.Bool
	var missing, temporary, unavailable atomic.Int32
	var late, mixed atomic.Bool
	oldRead := readArtifact
	defer func() { readArtifact = oldRead }()
	readArtifact = func(path string) ([]byte, error) {
		rev, _, pending, _ := manifestSnapshot()
		if len(pending) == 1 && pending[0].Revision == rev+1 {
			switch rev {
			case 13:
				time.Sleep(7100 * time.Millisecond)
			case 21:
				time.Sleep(9 * time.Second)
			}
		}
		return oldRead(path)
	}
	server := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rev, _, _ := executor.ActiveManifest()
		if r.Method == "PUT" {
			switch rev {
			case 14:
				if missing.Add(1) == 1 {
					panic(http.ErrAbortHandler)
				}
			}
		}
		if r.Method == "GET" && r.URL.Path == "/v0/config" {
			switch rev {
			case 13:
				if _, _, pending, _ := manifestSnapshot(); len(pending) == 1 && pending[0].Revision == 14 {
					overtaken.Store(true)
				}
			case 21:
				if _, _, pending, _ := manifestSnapshot(); len(pending) == 1 && pending[0].Revision == 22 {
					late.Store(true)
				}
			case 25:
				if mixed.CompareAndSwap(false, true) {
					fmt.Fprintf(w, `{"revision":25,"sha256":"%s","in_flight":[]}`, strings.Repeat("0", 64))
					return
				}
				w.WriteHeader(404)
				return
			case 17, 27:
				unavailable.Add(1)
				w.WriteHeader(404)
				return
			case 18:
				if temporary.Add(1) <= 2 {
					panic(http.ErrAbortHandler)
				}
			case 19:
				w.Write([]byte(`{"revision":19}`))
				return
			}
		}
		handler.ServeHTTP(w, r)
		if r.Method == "PUT" && (rev == 17 || rev == 18) {
			panic(http.ErrAbortHandler)
		}
		if r.Method == "PUT" {
			if rev, _, ok := executor.ActiveManifest(); ok && rev == 11 && dropped.CompareAndSwap(false, true) {
				panic(http.ErrAbortHandler)
			}
		}
	})}
	go server.Serve(l)
	defer server.Close()
	cmd := exec.Command(bin, "-test.run=^Test(Extended|CoreRollback)$", "-test.v")
	cmd.Dir = "../../../internal/profilecmd"
	cmd.Env = append(os.Environ(), "WB_TEST_HOME="+dir)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	t.Log(string(out))
	if !late.Load() || !mixed.Load() || !overtaken.Load() || missing.Load() != 2 || temporary.Load() < 3 || unavailable.Load() == 0 {
		t.Fatal("fault injection not exercised", overtaken.Load(), missing.Load(), temporary.Load(), unavailable.Load())
	}
	if rev, _, ok := executor.ActiveManifest(); !ok || rev != 28 || !dropped.Load() || len(tunnel.Rules()) != 1 {
		t.Fatal("missing rules or dropped response", rev, dropped.Load())
	}
}

type socketSnapshot struct {
	manifestIdentity
	Pending []manifestIdentity `json:"in_flight"`
}

func snapshotOf(active manifestIdentity, pending ...manifestIdentity) socketSnapshot {
	return socketSnapshot{active, append([]manifestIdentity{}, pending...)}
}

type installSocket struct {
	t      *testing.T
	client *http.Client
	base   manifestIdentity
	reads  chan chan string
}

// Keep the handler blocked after registration, before the executor lock.
func newInstallSocket(t *testing.T) *installSocket {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "artifacts"), 0700); err != nil {
		t.Fatal(err)
	}
	addr := filepath.Join(dir, "c.sock")
	l, err := net.Listen("unix", addr)
	if err != nil {
		t.Fatal(err)
	}
	oldDir, oldMode, oldRead := C.Path.HomeDir(), tunnel.Mode(), readArtifact
	t.Cleanup(func() { C.SetHomeDir(oldDir); tunnel.SetMode(oldMode); readArtifact = oldRead })
	p, pp, r, rp := tunnel.Proxies(), tunnel.Providers(), tunnel.Rules(), tunnel.RuleProviders()
	t.Cleanup(func() { tunnel.UpdateRouting(p, pp, r, nil, rp) })
	C.SetHomeDir(dir)
	tunnel.SetMode(tunnel.Rule)
	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", addr)
	}}
	s := &installSocket{t: t, client: &http.Client{Transport: tr, Timeout: 10 * time.Second}, reads: make(chan chan string)}
	rev, _, _ := executor.ActiveManifest()
	base := s.artifact(rev + 1)
	s.base = identityOf(base)
	stop := make(chan struct{})
	readArtifact = func(path string) ([]byte, error) {
		if filepath.Base(path) != base.ConfigRef+".json" {
			gate := make(chan string)
			select {
			case s.reads <- gate:
			case <-stop:
				return nil, os.ErrClosed
			}
			select {
			case action := <-gate:
				switch action {
				case "error":
					return nil, os.ErrPermission
				case "panic":
					panic(http.ErrAbortHandler)
				}
			case <-stop:
				return nil, os.ErrClosed
			}
		}
		return oldRead(path)
	}
	srv := &http.Server{Handler: router(false, "", "", Cors{}, true)}
	go srv.Serve(l)
	t.Cleanup(func() {
		close(stop)
		tr.CloseIdleConnections()
		if err := srv.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	})
	s.expectPut(s.put(base), 204)
	s.check(snapshotOf(s.base))
	return s
}

func identityOf(m config.CoreConfig) manifestIdentity { return manifestIdentity{m.Revision, m.SHA256} }

func (s *installSocket) artifact(rev uint64) config.CoreConfig {
	ref := fmt.Sprintf("r%d", rev)
	data := []byte(fmt.Sprintf(`{"rules":["MATCH,DIRECT"],"wellboard-routes":[{"rule_id":%q}]}`, ref))
	if err := os.WriteFile(filepath.Join(C.Path.HomeDir(), "artifacts", ref+".json"), data, 0600); err != nil {
		s.t.Fatal(err)
	}
	return config.CoreConfig{ProfileID: "test", Revision: rev, ConfigRef: ref, SHA256: fmt.Sprintf("%x", sha256.Sum256(data)), RuleIDs: []string{ref}, SocketRef: "core"}
}

const configURL = "http://core/v0/config"

type putResult struct {
	status int
	err    error
}

func (s *installSocket) put(m config.CoreConfig) <-chan putResult {
	b, err := json.Marshal(m)
	if err != nil {
		s.t.Fatal(err)
	}
	req, err := http.NewRequest("PUT", configURL, strings.NewReader(string(b)))
	if err != nil {
		s.t.Fatal(err)
	}
	done := make(chan putResult, 1)
	go func() {
		resp, err := s.client.Do(req)
		if err != nil {
			done <- putResult{err: err}
			return
		}
		resp.Body.Close()
		done <- putResult{status: resp.StatusCode}
	}()
	return done
}
func (s *installSocket) expectPut(done <-chan putResult, want int) {
	s.t.Helper()
	if got := <-done; got.status != want || got.err != nil {
		s.t.Fatalf("PUT: %d (%v), want %d", got.status, got.err, want)
	}
}
func (s *installSocket) pause(m config.CoreConfig) (chan string, <-chan putResult) {
	s.t.Helper()
	done := s.put(m)
	select {
	case gate := <-s.reads:
		return gate, done
	case got := <-done:
		s.t.Fatalf("PUT ended before read: %+v", got)
	}
	return nil, nil
}

func (s *installSocket) check(allowed ...socketSnapshot) {
	s.t.Helper()
	resp, err := s.client.Get(configURL)
	if err != nil {
		s.t.Error(err)
		return
	}
	defer resp.Body.Close()
	var got socketSnapshot
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil || resp.StatusCode != 200 {
		s.t.Errorf("GET: %d (%v)", resp.StatusCode, err)
		return
	}
	sort.Slice(got.Pending, func(i, j int) bool { return got.Pending[i].Revision < got.Pending[j].Revision })
	for _, want := range allowed {
		if reflect.DeepEqual(got, want) {
			return
		}
	}
	s.t.Errorf("GET: %+v, allowed %+v", got, allowed)
}

func TestInstallDuplicatePUT(t *testing.T) {
	s := newInstallSocket(t)
	for _, action := range []string{"error", "apply"} {
		m := s.artifact(s.base.Revision + 1)
		id := identityOf(m)
		a, first := s.pause(m)
		b, second := s.pause(m)
		s.check(snapshotOf(s.base, id, id))
		a <- action
		if action == "error" {
			s.expectPut(first, 422)
			// The old active identity alone would falsely indicate a mismatch.
			s.check(snapshotOf(s.base, id))
			b <- "apply"
			s.expectPut(second, 204)
		} else {
			s.expectPut(first, 204)
			s.check(snapshotOf(id, id))
			b <- "apply"
			s.expectPut(second, 422)
		}
		s.check(snapshotOf(id))
		s.base = id
	}
}

func TestInstallReverseCompletion(t *testing.T) {
	s := newInstallSocket(t)
	older, newer := s.artifact(s.base.Revision+1), s.artifact(s.base.Revision+2)
	a, first := s.pause(older)
	b, second := s.pause(newer)
	s.check(snapshotOf(s.base, identityOf(older), identityOf(newer)))
	b <- "apply"
	s.expectPut(second, 204)
	s.check(snapshotOf(identityOf(newer), identityOf(older)))
	a <- "apply"
	s.expectPut(first, 422)
	s.check(snapshotOf(identityOf(newer)))
}

func TestInstallConcurrentSnapshot(t *testing.T) {
	s := newInstallSocket(t)
	// Race GETs with one transition at a time; each has a finite set of legal snapshots.
	during := func(change func(), states ...socketSnapshot) {
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() { defer wg.Done(); <-start; s.check(states...) }()
		}
		defer wg.Wait()
		close(start)
		change()
	}
	active := s.base
	var pending []manifestIdentity
	var gates []chan string
	var results []<-chan putResult
	for i := 1; i <= 8; i++ {
		m := s.artifact(active.Revision + uint64(i))
		before := snapshotOf(active, pending...)
		pending = append(pending, identityOf(m))
		after := snapshotOf(active, pending...)
		during(func() { gate, done := s.pause(m); gates = append(gates, gate); results = append(results, done) }, before, after)
		s.check(after)
	}
	for i, g := range gates {
		next := pending[i]
		// Apply publishes before deferred removal. Old active without this PUT is impossible.
		after := snapshotOf(next, pending[i+1:]...)
		during(func() { g <- "apply"; s.expectPut(results[i], 204) }, snapshotOf(active, pending[i:]...), snapshotOf(next, pending[i:]...), after)
		s.check(after)
		active = next
	}
}

func TestInstallErrorCleanup(t *testing.T) {
	s := newInstallSocket(t)
	m := s.artifact(s.base.Revision + 1)
	missing := m
	missing.ConfigRef = "missing"
	s.expectPut(s.put(missing), 422)
	s.check(snapshotOf(s.base))
	gate, done := s.pause(m)
	s.check(snapshotOf(s.base, identityOf(m)))
	gate <- "error"
	s.expectPut(done, 422)
	s.check(snapshotOf(s.base))
	m.SHA256 = strings.Repeat("0", 64)
	gate, done = s.pause(m)
	s.check(snapshotOf(s.base, identityOf(m)))
	gate <- "apply"
	s.expectPut(done, 422)
	s.check(snapshotOf(s.base))
}

func TestInstallPanicCleanup(t *testing.T) {
	s := newInstallSocket(t)
	m := s.artifact(s.base.Revision + 1)
	gate, done := s.pause(m)
	s.check(snapshotOf(s.base, identityOf(m)))
	gate <- "panic"
	if got := <-done; !errors.Is(got.err, io.EOF) {
		t.Fatalf("want aborted connection, got %+v", got)
	}
	s.check(snapshotOf(s.base))
}
