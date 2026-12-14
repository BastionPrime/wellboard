package telemetry

import (
	"encoding/json"
	"sync"
	"time"
)

type Session struct {
	ID, Device, Destination, Protocol, Rule, Server, Action, Reason string
	Started, Ended                                                  time.Time
	Bytes                                                           uint64
}
type Delta struct {
	Updated []Session
	Closed  []string
}

// Keep serialized records in one bounded circular arena; no backing strings
// from the controller snapshot survive eviction. Each slot stores its length.
const maxSessions = 5000
const capacity = (8 << 20) - 4*maxSessions - 256

type History struct {
	mu                       sync.Mutex
	disabled                 bool
	active                   map[string]Session
	arena                    []byte
	sizes                    [maxSessions]int32
	head, count, start, used int
}

func (h *History) clear() { h.arena = nil; h.head = 0; h.start = 0; h.count = 0; h.used = 0 }
func (h *History) Clear() { h.mu.Lock(); defer h.mu.Unlock(); h.clear() }
func (h *History) Enable(on bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.disabled = !on
	if !on {
		h.clear()
	}
}

func (h *History) add(s Session) {
	if h.disabled {
		return
	}
	b, e := json.Marshal(s)
	if e != nil || len(b) > capacity {
		return
	}
	if h.arena == nil {
		h.arena = make([]byte, capacity)
	}
	for h.count == maxSessions || len(b)+h.used > capacity {
		n := int(h.sizes[h.head])
		h.head = (h.head + 1) % maxSessions
		h.count--
		h.used -= n
		h.start = (h.start + n) % capacity
	}
	pos := (h.start + h.used) % capacity
	n := copy(h.arena[pos:], b)
	copy(h.arena, b[n:])
	h.sizes[(h.head+h.count)%maxSessions] = int32(len(b))
	h.count++
	h.used += len(b)
}

// Update requires a complete successful snapshot, never a partial page.
func (h *History) Update(now time.Time, all []Session) Delta {
	h.mu.Lock()
	defer h.mu.Unlock()
	var d Delta
	next := make(map[string]Session, len(all))
	for _, s := range all {
		next[s.ID] = s
		if old, ok := h.active[s.ID]; !ok || old != s {
			d.Updated = append(d.Updated, s)
		}
	}
	for id, s := range h.active {
		if _, ok := next[id]; !ok {
			s.Ended = now
			h.add(s)
			d.Closed = append(d.Closed, id)
		}
	}
	h.active = next
	return d
}

func (h *History) Recent(limit int) []Session {
	h.mu.Lock()
	defer h.mu.Unlock()
	if limit < 1 || limit > 200 {
		limit = 200
	}
	out := make([]Session, 0, limit)
	end := (h.start + h.used) % capacity
	for i := 0; i < h.count && i < limit; i++ {
		size := int(h.sizes[(h.head+h.count-i-1)%maxSessions])
		end = (end + capacity - size) % capacity
		b := make([]byte, size)
		n := copy(b, h.arena[end:])
		copy(b[n:], h.arena)
		var s Session
		if json.Unmarshal(b, &s) == nil {
			out = append(out, s)
		}
	}
	return out
}
