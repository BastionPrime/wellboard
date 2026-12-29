package migration

import (
	"bytes"
	"net/netip"
	"strings"

	bolt "github.com/metacubex/bbolt"
	"github.com/miekg/dns"
)

// Cache keys are DNS question names, not routing-rule hostnames.
func shutdownQuestionName(host []byte) bool {
	if len(host) == 0 || len(host) > 253 || host[len(host)-1] == '.' {
		return false
	}
	name := string(host)
	if name == "key-offset-fake-ip" || name == "key-cycle-fake-ip" || name != strings.ToLower(name) {
		return false
	}
	var wire [255]byte
	fqdn := name + "."
	n, err := dns.PackDomainName(fqdn, wire[:], 0, nil, false)
	if err != nil || n <= 1 || n > len(wire) {
		return false
	}
	decoded, end, err := dns.UnpackDomainName(wire[:n], 0)
	return err == nil && end == n && decoded == fqdn
}

// A lookup of the DNS root stores IP -> "". Bolt rejects the empty reverse
// key. Only such pre-existing slots in the sealed archive count as singletons.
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
	rows, slots := 0, 0
	if err := pool.ForEach(func(k, v []byte) error {
		if len(k) == 0 || v == nil || rows >= 131071 {
			return ErrManualCacheChanged
		}
		if addr, ok := netip.AddrFromSlice(k); ok && network.Contains(addr) {
			slots++
		} else if len(v) == 0 {
			return ErrManualCacheChanged
		}
		rows++
		return nil
	}); err != nil || slots == 0 || rows <= slots+1 {
		return none, false
	}
	accounted := 1 // key-offset-fake-ip
	for i := 0; i < slots; i++ {
		pos = pos.Next()
		if !network.Contains(pos.Next()) || !pos.IsGlobalUnicast() {
			return none, false
		}
		ip := pos.AsSlice()
		host := pool.Get(ip)
		if host == nil {
			return none, false
		}
		accounted++
		if len(host) == 0 {
			continue
		}
		if alias, ok := netip.AddrFromSlice(host); ok && network.Contains(alias) {
			return none, false
		}
		if !shutdownQuestionName(host) || !bytes.Equal(pool.Get(host), ip) {
			return none, false
		}
		accounted++
	}
	if accounted != rows || !saved.Less(pos) {
		return none, false
	}
	return pos, true
}
