package telemetry

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestHistory(t *testing.T) {
	var h History
	now := time.Now()
	for i := 0; i < 5010; i++ {
		h.Update(now, []Session{{ID: strconv.Itoa(i)}})
	}
	if h.count != 5000 || h.Recent(1)[0].ID != "5008" {
		t.Fatal(h.count)
	}
	for i := 0; i < 10; i++ {
		h.add(Session{ID: strconv.Itoa(i), Device: strings.Repeat("a", 1<<20)})
	}
	if h.used > capacity || h.count != 7 || h.Recent(2)[1].ID != "8" {
		t.Fatal(h.used, h.count)
	}
	h.Enable(false)
	d := h.Update(now, nil)
	if len(d.Closed) != 1 || len(h.Recent(1)) != 0 || h.arena != nil {
		t.Fatal(d)
	}
}
