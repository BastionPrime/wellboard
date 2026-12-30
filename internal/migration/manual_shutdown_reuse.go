package migration

import (
	"bytes"
	"net/netip"

	bolt "github.com/metacubex/bbolt"
)

// An old tail can survive a restart at a lower offset. Mihomo reuses slots
// sequentially, deleting each old pair before writing both new directions.
func shutdownReuseCursor(previous, current *bolt.Tx, prefix netip.Prefix) (netip.Addr, bool) {
	var none netip.Addr
	if previous == nil || current == nil || previous.Writable() || current.Writable() || previous.ID() <= 0 || current.ID() <= previous.ID() {
		return none, false
	}
	old, now := previous.Bucket([]byte("fakeip")), current.Bucket([]byte("fakeip"))
	if old == nil || now == nil || old.Sequence() != now.Sequence() {
		return none, false
	}
	initial, saved := archivedPosition(previous), archivedPosition(current)
	if !initial.Is4() || !saved.Is4() || saved.Less(initial) {
		return none, false
	}
	tail, ok := shutdownPoolEnd(old, prefix, initial)
	if !ok {
		return none, false
	}
	if last, valid := shutdownPoolEnd(now, prefix, saved); !valid || last != tail {
		return none, false
	}
	pos, count := saved, 0
	for ip := prefix.Masked().Addr().Next().Next().Next().Next(); !tail.Less(ip); ip = ip.Next() {
		key := ip.AsSlice()
		a, b := old.Get(key), now.Get(key)
		if bytes.Equal(a, b) {
			continue
		}
		if ip != pos.Next() || len(a) == 0 || len(b) == 0 {
			return none, false
		}
		// Both snapshots have verified reverse mappings. A previous name can
		// miss Lookup only after its old slot was evicted earlier in this run.
		if prior := old.Get(b); prior != nil {
			from, ok := netip.AddrFromSlice(prior)
			if !ok || !from.Is4() || !saved.Less(from) || !from.Less(ip) {
				return none, false
			}
		}
		pos = ip
		count++
	}
	if count == 0 || !pos.Less(tail) || current.ID()-previous.ID() < 1+3*count {
		return none, false
	}
	return pos, true
}
