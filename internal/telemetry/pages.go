package telemetry

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	c "github.com/wellboard/wellboard/internal/contracts"
	"github.com/wellboard/wellboard/internal/model"
	"sort"
	"strings"
	"sync"
)

// Only cache bounded page fingerprints, never raw controller payloads.
type page struct {
	cursor string
	key    c.Request
	rows   map[string][32]byte
}
type Pages struct {
	Networks func(context.Context) map[string][]string
	Snapshot func(context.Context) ([]json.RawMessage, error)
	mu       sync.Mutex
	cache    [16]page
	next     int
}

func socketEvidence(row model.Connection) bool {
	return row.Protocol == "tcp" && row.SocketInterface != "" && (row.InterfaceSource == "bound" || row.InterfaceSource == "local_address")
}

func match(r c.Request, v model.Connection) bool {
	return (r.Family == 0 || r.Family == v.Family) && (r.DeviceID == "" || r.DeviceID == v.DeviceID) && (r.RuleID == "" || r.RuleID == v.RuleID) && (r.ServerID == "" || r.ServerID == v.ServerID) && (r.Protocol == "" || r.Protocol == v.Protocol) && (r.Domain == "" || strings.EqualFold(v.Domain, r.Domain)) && (r.IP == "" || r.IP == v.SourceIP || r.IP == v.DestinationIP)
}
func (p *Pages) Run(ctx context.Context, name string, r c.Request) (any, error) {
	if r.Limit == 0 {
		r.Limit = 50
	}
	if name != "connections.list" || p.Snapshot == nil || r.Limit < 1 || r.Limit > 200 || r.Offset < 0 || r.Offset > 100000 {
		return nil, errors.New("invalid page")
	}
	raw, e := p.Snapshot(ctx)
	if e != nil {
		return nil, e
	}
	if raw == nil {
		return nil, errors.New("missing snapshot")
	}
	rows := map[string]model.Connection{}
	ids := []string{}
	for _, b := range raw {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var v model.Connection
		if json.Unmarshal(b, &v) != nil || !model.ValidID(v.ID) || (v.Protocol != "tcp" && v.Protocol != "udp") {
			return nil, errors.New("invalid connection")
		}
		if !match(r, v) {
			continue
		}
		if _, ok := rows[v.ID]; ok {
			return nil, errors.New("duplicate connection")
		}
		rows[v.ID] = v
		ids = append(ids, v.ID)
	}
	sort.Strings(ids)
	window := ids[min(len(ids), r.Offset):min(len(ids), r.Offset+r.Limit)]
	var networks map[string][]string
	for _, id := range window {
		row := rows[id]
		if p.Networks != nil && (socketEvidence(row) || row.EgressInterface != "") {
			networks = p.Networks(ctx)
			break
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	out := c.Connections{Cursor: model.NewID(), Total: len(ids), Connections: []model.Connection{}}
	since := r.Since
	r.Since = ""
	now := page{out.Cursor, r, map[string][32]byte{}}
	p.mu.Lock()
	defer p.mu.Unlock()
	var old map[string][32]byte
	for _, v := range p.cache {
		if since != "" && v.cursor == since && v.key == r {
			old = v.rows
			out.BaseCursor = since
			break
		}
	}
	for _, id := range window {
		row := rows[id]
		row.SocketNetworks = nil
		row.EgressNetworks = nil
		if row.EgressInterface != "" {
			row.EgressNetworks = networks[row.EgressInterface]
		}
		if socketEvidence(row) {
			row.SocketNetworks = networks[row.SocketInterface]
		}
		b, _ := json.Marshal(row)
		now.rows[id] = sha256.Sum256(b)
		if hash, ok := old[id]; !ok || hash != now.rows[id] {
			out.Connections = append(out.Connections, row)
		}
	}
	for id := range old {
		if _, ok := now.rows[id]; !ok {
			out.Removed = append(out.Removed, id)
		}
	}
	sort.Strings(out.Removed)
	p.cache[p.next] = now
	p.next = (p.next + 1) % len(p.cache)
	return out, nil
}
