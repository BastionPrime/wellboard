package migration

import (
	"bytes"
	"net/netip"
	"strings"

	bolt "github.com/metacubex/bbolt"
	"github.com/wellboard/wellboard/internal/model"
)

// Before the first wrap, the allocator starts at network+4. Every allocated
// address has exactly two rows, but the cursor is written only at shutdown.
func shutdownPoolEnd(pool *bolt.Bucket, network netip.Prefix, saved netip.Addr) (netip.Addr, bool) {
	var none netip.Addr
	if pool == nil || !network.IsValid() || !network.Addr().Is4() || network.Bits() > 29 || !network.Contains(saved) ||
		!bytes.Equal(pool.Get([]byte("key-offset-fake-ip")), saved.AsSlice()) || pool.Get([]byte("key-cycle-fake-ip")) != nil {
		return none, false
	}
	pos := network.Masked().Addr().Next().Next().Next()
	if saved.Less(pos) {
		return none, false
	}
	rows := 0
	if err := pool.ForEach(func(k, v []byte) error {
		if len(k) == 0 || len(v) == 0 || rows >= 131071 {
			return ErrManualCacheChanged
		}
		rows++
		return nil
	}); err != nil || rows < 3 || rows%2 != 1 {
		return none, false
	}
	for i := 0; i < rows/2; i++ {
		pos = pos.Next()
		if !network.Contains(pos.Next()) || !pos.IsGlobalUnicast() {
			return none, false
		}
		ip := pos.AsSlice()
		host := pool.Get(ip)
		if len(host) == 0 || len(host) > 253 || !bytes.Equal(pool.Get(host), ip) {
			return none, false
		}
		if alias, ok := netip.AddrFromSlice(host); ok && network.Contains(alias) {
			return none, false
		}
		name := string(host)
		if name == "key-offset-fake-ip" || name == "key-cycle-fake-ip" || !model.ValidDomain(name) || name != strings.ToLower(name) {
			return none, false
		}
	}
	if !saved.Less(pos) {
		return none, false
	}
	return pos, true
}
