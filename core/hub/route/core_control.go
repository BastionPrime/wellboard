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
	"time"
)

func registerCoreControl(r chi.Router) {
	r.Get("/v0/config", func(w http.ResponseWriter, r *http.Request) {
		rev, digest, ok := executor.ActiveManifest()
		if !ok {
			w.WriteHeader(404)
			return
		}
		render.JSON(w, r, map[string]any{"revision": rev, "sha256": digest})
	})
	r.Put("/v0/config", applyManifest)
	r.Post("/v0/config/check", applyManifest)
	r.Get("/v0/connections", func(w http.ResponseWriter, r *http.Request) {
		events := []statistic.ConnectionEvent{}
		now := time.Now()
		statistic.DefaultManager.Range(func(c statistic.Tracker) bool {
			if event, ok := c.Info().Event(now); ok {
				events = append(events, event)
			}
			return true
		})
		render.JSON(w, r, map[string]any{"total": len(events), "connections": events})
	})
}
func applyManifest(w http.ResponseWriter, r *http.Request) {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	m, e := config.DecodeManifest(b)
	if err != nil || e != nil || m.SocketRef != "core" {
		w.WriteHeader(400)
		return
	}
	// Only opaque IDs under the private Core directory; never open a caller-provided path.
	path := filepath.Join(C.Path.HomeDir(), "artifacts", m.ConfigRef+".json")
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Size() > 8<<20 {
		w.WriteHeader(422)
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		w.WriteHeader(422)
		return
	}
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
