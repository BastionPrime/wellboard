package route

import (
	"github.com/metacubex/chi"
	"github.com/metacubex/chi/render"
	"github.com/metacubex/http"
	"github.com/metacubex/mihomo/config"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/hub/executor"
	"github.com/metacubex/mihomo/tunnel/statistic"
	"io"
	"os"
	"path/filepath"
	"sync"
)

type manifestIdentity struct {
	Revision uint64 `json:"revision"`
	SHA256   string `json:"sha256"`
}

// Track requests, not distinct identities: identical PUTs may overlap.
var installations = struct {
	sync.Mutex
	pending map[*manifestIdentity]struct{}
}{pending: make(map[*manifestIdentity]struct{})}

func registerInstall(id manifestIdentity) func() {
	installations.Lock()
	installations.pending[&id] = struct{}{}
	installations.Unlock()
	return func() {
		installations.Lock()
		delete(installations.pending, &id)
		installations.Unlock()
	}
}

func manifestSnapshot() (uint64, string, []manifestIdentity, bool) {
	// Freeze registration and completion across the executor's locked read.
	installations.Lock()
	defer installations.Unlock()
	rev, digest, ok := executor.ActiveManifest()
	pending := make([]manifestIdentity, 0, len(installations.pending))
	for id := range installations.pending {
		pending = append(pending, *id)
	}
	return rev, digest, pending, ok
}

var routingChange sync.RWMutex

func registerCoreControl(r chi.Router) {
	r.Post("/v0/server-check", checkManagedServer)
	r.Post("/v0/probe", probeManaged)
	r.Get("/v0/config", func(w http.ResponseWriter, r *http.Request) {
		rev, digest, pending, ok := manifestSnapshot()
		if !ok {
			w.WriteHeader(404)
			return
		}
		render.JSON(w, r, map[string]any{"revision": rev, "sha256": digest, "in_flight": pending})
	})
	r.Put("/v0/config", applyManifest)
	r.Post("/v0/config/check", applyManifest)
	r.Post("/v0/connection-close", closeManagedConnection)
	r.Get("/v0/connections", func(w http.ResponseWriter, r *http.Request) {
		events := statistic.DefaultManager.ConnectionEvents(r.Context())
		render.JSON(w, r, map[string]any{"total": len(events), "connections": events})
	})
}

var readArtifact = os.ReadFile

func applyManifest(w http.ResponseWriter, r *http.Request) {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	m, e := config.DecodeManifest(b)
	if err != nil || e != nil || m.SocketRef != "core" {
		w.WriteHeader(400)
		return
	}
	if r.Method == http.MethodPut {
		done := registerInstall(manifestIdentity{m.Revision, m.SHA256})
		defer done()
	}
	// Only opaque IDs under the private Core directory; never open a caller-provided path.
	path := filepath.Join(C.Path.HomeDir(), "artifacts", m.ConfigRef+".json")
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Size() > 8<<20 {
		w.WriteHeader(422)
		return
	}
	data, err := readArtifact(path)
	if err != nil {
		w.WriteHeader(422)
		return
	}
	routingChange.Lock()
	defer routingChange.Unlock()
	if r.Method == http.MethodPost {
		if !executor.CheckManifest(m, data) {
			w.WriteHeader(422)
			return
		}
	} else if !executor.ApplyManifest(m, data) {
		w.WriteHeader(422)
		return
	}
	w.WriteHeader(204)
}
