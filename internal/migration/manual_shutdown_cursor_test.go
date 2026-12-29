package migration

import (
	"fmt"
	"net/netip"
	"path/filepath"
	"testing"

	bolt "github.com/metacubex/bbolt"
)

func TestShutdownQuestionName(t *testing.T) {
	for _, name := range []string{"ordinary.invalid", "_service._tcp.example.invalid", "trailing-.example.invalid", "-first.example.invalid", `escaped\.dot.example.invalid`} {
		if !shutdownQuestionName([]byte(name)) {
			t.Errorf("valid DNS question rejected: %q", name)
		}
	}
	for _, name := range []string{"", ".", "x.", "A.example", "x..invalid", "key-offset-fake-ip", "key-cycle-fake-ip", "zero\x00.example", "bad\nname", `a\`, `\097.invalid`, fmt.Sprintf("%064d.invalid", 1), fmt.Sprintf("%0254d", 1)} {
		if shutdownQuestionName([]byte(name)) {
			t.Errorf("invalid DNS question accepted: %q", name)
		}
	}
}

func TestShutdownPoolEnd(t *testing.T) {
	ip := func(n byte) netip.Addr { return netip.AddrFrom4([4]byte{198, 18, 0, n}) }
	host := func(n byte) []byte { return []byte(fmt.Sprintf("host-%d.example.invalid", n)) }
	offset := []byte("key-offset-fake-ip")
	const network = "198.18.0.1/16"
	const small = "198.18.0.1/29"

	for _, tc := range []struct {
		name   string
		prefix string
		saved  byte
		last   byte
		change func(*bolt.Bucket) error
		want   byte // zero means no provable advance
	}{
		{"first allocation", network, 3, 4, nil, 4},
		{"fifteen new pairs", network, 4, 19, nil, 19},
		{"last usable address", small, 5, 6, nil, 6},
		{"empty pool", network, 3, 3, nil, 0},
		{"already current", network, 5, 5, nil, 0},
		{"would move backwards", network, 6, 5, nil, 0},
		{"before initial position", network, 2, 5, nil, 0},
		{"broadcast", small, 5, 7, nil, 0},
		{"outside prefix", small, 5, 8, nil, 0},
		{"too small", "198.18.0.1/30", 3, 4, nil, 0},
		{"IPv6", "2001:db8::1/64", 3, 4, nil, 0},
		{"missing offset", network, 4, 6, func(b *bolt.Bucket) error {
			return b.Delete(offset)
		}, 0},
		{"forged offset", network, 4, 6, func(b *bolt.Bucket) error {
			return b.Put(offset, ip(5).AsSlice())
		}, 0},
		{"gap before saved", network, 5, 6, func(b *bolt.Bucket) error {
			if err := b.Delete(ip(4).AsSlice()); err != nil {
				return err
			}
			return b.Delete(host(4))
		}, 0},
		{"gap after saved", network, 4, 7, func(b *bolt.Bucket) error {
			if err := b.Delete(ip(6).AsSlice()); err != nil {
				return err
			}
			return b.Delete(host(6))
		}, 0},
		{"missing IP key", network, 4, 6, func(b *bolt.Bucket) error {
			return b.Delete(ip(6).AsSlice())
		}, 0},
		{"missing host key", network, 4, 6, func(b *bolt.Bucket) error {
			return b.Delete(host(6))
		}, 0},
		{"wrong reverse mapping", network, 4, 6, func(b *bolt.Bucket) error {
			return b.Put(ip(5).AsSlice(), host(6))
		}, 0},
		{"extra host", network, 4, 6, func(b *bolt.Bucket) error {
			return b.Put(host(9), ip(5).AsSlice())
		}, 0},
		{"cycle", network, 4, 6, func(b *bolt.Bucket) error {
			return b.Put([]byte("key-cycle-fake-ip"), []byte{0})
		}, 0},
		{"unknown row", network, 4, 6, func(b *bolt.Bucket) error {
			return b.Put([]byte("other"), []byte("unexpected"))
		}, 0},
		{"noncanonical name", network, 4, 6, func(b *bolt.Bucket) error {
			if err := b.Delete(host(6)); err != nil {
				return err
			}
			if err := b.Put(ip(6).AsSlice(), []byte("Host-6.example.invalid")); err != nil {
				return err
			}
			return b.Put([]byte("Host-6.example.invalid"), ip(6).AsSlice())
		}, 0},
		{"two unrelated rows", network, 4, 6, func(b *bolt.Bucket) error {
			if err := b.Put([]byte("foreign"), []byte("first")); err != nil {
				return err
			}
			return b.Put([]byte("another"), []byte("second"))
		}, 0},
		{"empty archived answer", network, 4, 6, func(b *bolt.Bucket) error {
			if err := b.Delete(host(5)); err != nil {
				return err
			}
			return b.Put(ip(5).AsSlice(), []byte{})
		}, 6},
		{"empty tail", network, 4, 6, func(b *bolt.Bucket) error {
			if err := b.Delete(host(6)); err != nil {
				return err
			}
			return b.Put(ip(6).AsSlice(), []byte{})
		}, 6},
		{"empty with stale reverse", network, 4, 6, func(b *bolt.Bucket) error {
			return b.Put(ip(5).AsSlice(), []byte{})
		}, 0},
		{"empty at wrong key", network, 4, 6, func(b *bolt.Bucket) error {
			return b.Put([]byte("foreign"), []byte{})
		}, 0},
		{"empty after gap", network, 4, 6, func(b *bolt.Bucket) error {
			return b.Put(ip(8).AsSlice(), []byte{})
		}, 0},
		{"empty before start", network, 4, 6, func(b *bolt.Bucket) error {
			return b.Put(ip(3).AsSlice(), []byte{})
		}, 0},
		{"only empty addresses", network, 4, 6, func(b *bolt.Bucket) error {
			for i := byte(4); i <= 6; i++ {
				if err := b.Delete(host(i)); err != nil {
					return err
				}
				if err := b.Put(ip(i).AsSlice(), []byte{}); err != nil {
					return err
				}
			}
			return nil
		}, 0},
		{"embedded empty label", network, 4, 6, func(b *bolt.Bucket) error {
			if err := b.Delete(host(6)); err != nil {
				return err
			}
			if err := b.Put(ip(6).AsSlice(), []byte("a..b")); err != nil {
				return err
			}
			return b.Put([]byte("a..b"), ip(6).AsSlice())
		}, 0},
		{"nested bucket", network, 4, 6, func(b *bolt.Bucket) error {
			_, err := b.CreateBucket([]byte("nested"))
			return err
		}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, err := bolt.Open(filepath.Join(t.TempDir(), "cache.db"), 0600, nil)
			manualUCIMust(t, err)
			defer func() { manualUCIMust(t, db.Close()) }()
			bucket := []byte("fakeip")
			saved := ip(tc.saved)
			manualUCIMust(t, db.Update(func(tx *bolt.Tx) error {
				pool, err := tx.CreateBucket(bucket)
				if err != nil {
					return err
				}
				if err := pool.Put(offset, saved.AsSlice()); err != nil {
					return err
				}
				for n := byte(4); n <= tc.last; n++ {
					addr, domain := ip(n).AsSlice(), host(n)
					if err := pool.Put(addr, domain); err != nil {
						return err
					}
					if err := pool.Put(domain, addr); err != nil {
						return err
					}
				}
				if tc.change != nil {
					return tc.change(pool)
				}
				return nil
			}))
			manualUCIMust(t, db.View(func(tx *bolt.Tx) error {
				got, ok := shutdownPoolEnd(tx.Bucket(bucket), netip.MustParsePrefix(tc.prefix), saved)
				if ok != (tc.want != 0) || ok && got != ip(tc.want) {
					t.Fatalf("shutdownPoolEnd() = (%v, %t), want end octet %d (0 means refusal)", got, ok, tc.want)
				}
				return nil
			}))
		})
	}
}
