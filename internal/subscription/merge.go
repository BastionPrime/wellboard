package subscription

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"reflect"
	"sort"
	"strconv"

	"github.com/wellboard/wellboard/internal/model"
)

// MergeResult describes what one merge did — surfaced for logs and tests.
type MergeResult struct {
	Added    int
	Updated  int
	Stale    int
	Deleted  int
	Conflict bool `json:"-"`
}

// MatchKey is the 5.7.5 identity of a server within its source:
// (name, server, port). source_id is implicit — merge runs per source.
type MatchKey struct {
	Name   string
	Server string
	Port   string
}

// Key extracts the match key from a proxy dictionary. Port is normalized
// across int/string/float64 encodings (JSON/YAML decode differences).
func Key(p map[string]any) MatchKey {
	return MatchKey{
		Name:   asString(p["name"]),
		Server: asString(p["server"]),
		Port:   asString(p["port"]),
	}
}

// ServerID derives a stable server ID (FR-3.4) from the source and the
// match key: srv_<first 8 hex of sha256(sourceID|name|server|port)>. The
// same subscription maps to the same IDs across restarts and reinstalls.
func ServerID(sourceID string, key MatchKey) string {
	sum := sha256.Sum256([]byte(sourceID + "|" + key.Name + "|" + key.Server + "|" + key.Port))
	return "srv_" + hex.EncodeToString(sum[:])[:8]
}

func conflictingDefinitions(proxies []map[string]any) bool {
	first := make(map[MatchKey]map[string]any, len(proxies))
	for _, proxy := range proxies {
		key := Key(proxy)
		prev, found := first[key]
		if !found {
			first[key] = proxy
			continue
		}
		if len(prev) != len(proxy) {
			return true
		}
		for field, value := range proxy {
			if field == "port" {
				continue
			} // Key already normalized its wire type.
			if old, ok := prev[field]; !ok || !reflect.DeepEqual(old, value) {
				return true
			}
		}
	}
	return false
}

// Merge folds the fetched proxies of one source into the state server
// pool (5.7.5). Servers are matched by (name, server, port) within the
// source:
//
//   - present servers are updated in place — ID, DelayMS and Stale flag
//     reset (FR-3.4 stable IDs; FR-4.8 routes keep working);
//   - previously-known servers absent now become Stale (consecutive miss
//     counter +1) and are deleted after StaleAfterUpdates misses only
//     if no route or group still references them;
//   - new servers get stable derived IDs;
//   - servers of OTHER sources are untouched.
//
// Miss counting lives in model.Server.StaleMisses (schema v2); the
// migration in the store seeds it from the old raw-map encoding.
func Merge(st *model.State, sourceID string, proxies []map[string]any) MergeResult {
	if conflictingDefinitions(proxies) {
		return MergeResult{Conflict: true}
	}
	res := MergeResult{}

	// Index current servers of this source by match key.
	current := map[MatchKey]int{}
	pinnedByEndpoint := map[string]int{}
	for i, s := range st.Servers {
		if s.SourceID != sourceID {
			continue
		}
		current[MatchKey{Name: s.Name, Server: rawStr(s.Raw, "server"), Port: rawStr(s.Raw, "port")}] = i
		if s.Pinned {
			pinnedByEndpoint[rawStr(s.Raw, "server")+"|"+rawStr(s.Raw, "port")] = i
		}
	}

	seen := map[MatchKey]bool{}
	// endpointSeen guards pinned servers that were matched by endpoint
	// (not by their stale name): their key differs from the proxy key, so
	// the rebuild below must not count them as missing.
	endpointSeen := map[int]bool{}
	for _, p := range proxies {
		key := Key(p)
		if key.Name == "" || key.Server == "" {
			continue // unusable entry
		}
		if seen[key] {
			continue // equivalent entry in one answer
		}
		seen[key] = true

		raw := cloneRaw(p)
		typ := asString(p["type"])

		idx, ok := current[key]
		if !ok {
			// A pinned server keeps its identity (name/raw) even when
			// the subscription renamed the entry or dropped the old
			// name: match by endpoint (server, port) within the source.
			if pi, ok2 := pinnedByEndpoint[key.Server+"|"+key.Port]; ok2 {
				idx, ok = pi, true
				endpointSeen[idx] = true
			}
		}
		if ok {
			srv := &st.Servers[idx]
			if !srv.Pinned {
				srv.Raw = raw
				srv.Type = typ
				srv.Name = key.Name
			}
			srv.Stale = false
			srv.StaleMisses = 0
			res.Updated++
			continue
		}
		st.Servers = append(st.Servers, model.Server{
			ID:          ServerID(sourceID, key),
			SourceID:    sourceID,
			Name:        key.Name,
			Type:        typ,
			Raw:         raw,
			StaleMisses: 0,
		})
		res.Added++
	}

	// Rebuild: vanished servers go stale (miss counter), deleted at the
	// window; everything else (incl. other sources) passes through.
	referenced := map[string]bool{}
	for _, r := range st.Routes {
		referenced[r.Target.ID] = true
	}
	for _, g := range st.Groups {
		for _, id := range g.Members {
			referenced[id] = true
		}
	}
	next := make([]model.Server, 0, len(st.Servers))
	for i := range st.Servers {
		s := st.Servers[i]
		if s.SourceID != sourceID {
			next = append(next, s)
			continue
		}
		key := MatchKey{Name: s.Name, Server: rawStr(s.Raw, "server"), Port: rawStr(s.Raw, "port")}
		if seen[key] || endpointSeen[i] {
			next = append(next, s)
			continue
		}
		if s.Pinned {
			// Absent from this refresh but pinned: keep the server and
			// surface «нет в подписке» (Stale) — pin only blocks the
			// deletion window (OPE-4113).
			s.Stale = true
			next = append(next, s)
			res.Stale++
			continue
		}
		miss := s.StaleMisses + 1
		if miss >= StaleAfterUpdates && !referenced[s.ID] {
			res.Deleted++
			continue
		}
		s.Stale = true
		s.StaleMisses = miss
		next = append(next, s)
		res.Stale++
	}
	st.Servers = next
	return res
}

// StaleServerIDs returns the IDs of stale servers of the given source
// (routes pointing at them are "target lost", FR-4.8).
func StaleServerIDs(st *model.State, sourceID string) []string {
	var out []string
	for _, s := range st.Servers {
		if s.SourceID == sourceID && s.Stale {
			out = append(out, s.ID)
		}
	}
	sort.Strings(out)
	return out
}

// cloneRaw copies the proxy map so later state mutations cannot alias the
// parsed document.
func cloneRaw(p map[string]any) map[string]any {
	raw := make(map[string]any, len(p))
	for k, v := range p {
		raw[k] = v
	}
	return raw
}

// rawStr reads a normalized string field from the stored raw proxy map.
func rawStr(raw map[string]any, key string) string {
	if raw == nil {
		return ""
	}
	return asString(raw[key])
}

// asString renders a JSON/YAML-decoded value as a stable string (ports
// arrive as int, string or float64 depending on the decoding path).
func asString(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case int:
		return strconv.Itoa(t)
	case int64:
		return strconv.FormatInt(t, 10)
	case float64:
		if t == float64(int64(t)) {
			return strconv.FormatInt(int64(t), 10)
		}
		return fmt.Sprintf("%v", t)
	case uint16:
		return strconv.Itoa(int(t))
	case int32:
		return strconv.Itoa(int(t))
	default:
		return fmt.Sprintf("%v", t)
	}
}
