package route

import (
	"encoding/json"
	"io"
	"regexp"
	"sync"
	"time"

	"github.com/metacubex/chi/render"
	"github.com/metacubex/http"
	"github.com/metacubex/mihomo/tunnel/statistic"
)

var connectionID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
var closingConnections sync.Map

func readConnectionID(body io.Reader) (string, bool) {
	dec := json.NewDecoder(body)
	for _, want := range []any{json.Delim('{'), "id"} {
		if token, err := dec.Token(); err != nil || token != want {
			return "", false
		}
	}
	var id string
	if dec.Decode(&id) != nil || !connectionID.MatchString(id) {
		return "", false
	}
	if end, err := dec.Token(); err != nil || end != json.Delim('}') {
		return "", false
	}
	_, err := dec.Token()
	return id, err == io.EOF
}

func closeManagedConnection(w http.ResponseWriter, r *http.Request) {
	id, ok := readConnectionID(http.MaxBytesReader(w, r.Body, 256))
	if !ok || r.URL.RawQuery != "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if _, busy := closingConnections.LoadOrStore(id, struct{}{}); busy {
		w.WriteHeader(http.StatusConflict)
		return
	}
	defer closingConnections.Delete(id)
	m := statistic.DefaultManager
	closed := false
	if tracker := m.Get(id); tracker != nil && tracker.Info() != nil {
		event, visible := tracker.Info().Event(time.Now())
		if visible && event.ID == id && m.Get(id) == tracker {
			if r.Context().Err() != nil {
				w.WriteHeader(http.StatusRequestTimeout)
				return
			}
			if err := tracker.Close(); err != nil || m.Get(id) == tracker {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			closed = true
		}
	}
	render.JSON(w, r, map[string]any{"id": id, "closed": closed})
}
