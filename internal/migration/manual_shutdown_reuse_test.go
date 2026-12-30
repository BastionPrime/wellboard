package migration

import (
	"bytes"
	"fmt"
	"net/netip"
	"path/filepath"
	"testing"

	bolt "github.com/metacubex/bbolt"
)

func TestShutdownReuseCursor(t *testing.T) {
	const slots = 5906
	bucket := []byte("fakeip")
	offset := []byte("key-offset-fake-ip")
	prefix := netip.MustParsePrefix("198.18.0.1/16")
	ip := func(n int) netip.Addr {
		n += 3 // The first allocation is 198.18.0.4.
		return netip.AddrFrom4([4]byte{198, 18, byte(n >> 8), byte(n)})
	}
	host := func(kind string, n int) []byte {
		return []byte(fmt.Sprintf("%s-%05d.example.invalid", kind, n))
	}
	var reused [26]int
	for i := range reused {
		reused[i] = slots - 781 + 1 + i
	}

	const bpiSaved = slots - 755
	var bpiReused [111]int
	for i := range bpiReused {
		bpiReused[i] = bpiSaved + 1 + i
	}

	for _, tc := range []struct {
		name         string
		replacements []int
		reuse        map[int]int // Target slot -> slot holding the name in the previous snapshot.
		invalidOrder bool
		alter        func(*bolt.Bucket) error
		merge        int // Number of initial writes to group in one transaction.
	}{
		{name: "BPI", replacements: reused[:]},
		{name: "BPI forward name reuse", replacements: bpiReused[:], reuse: map[int]int{bpiSaved + 111: bpiSaved + 1}},
		{name: "forward name reuse", replacements: []int{5, 6}, reuse: map[int]int{6: 5}},
		{name: "backward name reuse", replacements: []int{5, 6}, reuse: map[int]int{5: 6}, invalidOrder: true},
		{name: "name swap", replacements: []int{5, 6}, reuse: map[int]int{5: 6, 6: 5}, invalidOrder: true},
		{name: "two replacements", replacements: []int{5, 6}},
		{name: "gap in replacements", replacements: []int{5, 7}},
		{name: "late start", replacements: []int{6, 7}},
		{name: "replacement before offset", replacements: []int{3, 5, 6}},
		{name: "backward offset", replacements: []int{5, 6}},
		{name: "forward only", replacements: []int{5, 6}, alter: func(b *bolt.Bucket) error {
			return b.Delete(host("new", 5))
		}},
		{name: "stale reverse", replacements: []int{5, 6}, alter: func(b *bolt.Bucket) error {
			return b.Put(host("old", 5), ip(5).AsSlice())
		}},
		{name: "missing slot", replacements: []int{5, 6}, alter: func(b *bolt.Bucket) error {
			if err := b.Delete(host("old", 9)); err != nil {
				return err
			}
			return b.Delete(ip(9).AsSlice())
		}},
		{name: "cycle", replacements: []int{5, 6}, alter: func(b *bolt.Bucket) error {
			return b.Put([]byte("key-cycle-fake-ip"), []byte{0})
		}},
		{name: "foreign prefix", replacements: []int{5, 6}},
		{name: "no unchanged tail", replacements: []int{5, 6, 7, 8, 9, 10, 11, 12}},
		{name: "no replacements"},
		{name: "one transaction", replacements: []int{5, 6}, merge: 7},
		{name: "one transaction short", replacements: []int{5, 6}, merge: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			last, oldOffset, saved := 12, 3, 4
			var want netip.Addr
			selected, group := []byte("selected"), []byte("group-0")
			bpiForward := tc.name == "BPI forward name reuse"
			switch tc.name {
			case "BPI":
				last, oldOffset, saved = slots, slots-817, slots-781
				want = ip(slots - 755)
			case "BPI forward name reuse":
				last, oldOffset, saved = slots, slots-781, bpiSaved
				want = ip(saved + len(tc.replacements))
			case "two replacements", "forward name reuse":
				want = ip(6)
			case "backward offset":
				oldOffset = 6
			case "no replacements":
				oldOffset = saved
			}

			// Reserve mmap space so commits can proceed with the previous reader open.
			db, err := bolt.Open(filepath.Join(t.TempDir(), "cache.db"), 0600, &bolt.Options{InitialMmapSize: 64 << 20})
			manualUCIMust(t, err)
			defer func() { manualUCIMust(t, db.Close()) }()
			manualUCIMust(t, db.Update(func(tx *bolt.Tx) error {
				if bpiForward {
					b, err := tx.CreateBucket(selected)
					if err != nil {
						return err
					}
					if err := b.Put(group, []byte("server-03")); err != nil {
						return err
					}
				}
				b, err := tx.CreateBucket(bucket)
				if err != nil {
					return err
				}
				for n := 1; n <= last; n++ {
					addr := ip(n).AsSlice()
					name := host("old", n)
					if last == slots && (n == 141 || n == 2654 || n == 5557) {
						name = []byte{}
					}
					if err := b.Put(addr, name); err != nil {
						return err
					}
					if len(name) != 0 {
						if err := b.Put(name, addr); err != nil {
							return err
						}
					}
				}
				return b.Put(offset, ip(oldOffset).AsSlice())
			}))
			previous, err := db.Begin(false)
			manualUCIMust(t, err)
			defer func() { manualUCIMust(t, previous.Rollback()) }()

			writes := []func(*bolt.Bucket) error{func(b *bolt.Bucket) error {
				return b.Put(offset, ip(saved).AsSlice())
			}}
			for _, n := range tc.replacements {
				addr, oldName, newName := ip(n).AsSlice(), host("old", n), host("new", n)
				if source, ok := tc.reuse[n]; ok {
					newName = host("old", source)
				}
				writes = append(writes, func(b *bolt.Bucket) error {
					if err := b.Delete(addr); err != nil {
						return err
					}
					// Preserve an already reassigned reverse key in the invalid-order fixtures.
					if tc.invalidOrder && !bytes.Equal(b.Get(oldName), addr) {
						return nil
					}
					return b.Delete(oldName)
				}, func(b *bolt.Bucket) error {
					return b.Put(addr, newName)
				}, func(b *bolt.Bucket) error {
					return b.Put(newName, addr)
				})
			}
			if tc.alter != nil {
				writes = append(writes, tc.alter)
			}
			batch := max(1, tc.merge)
			wantDiff := len(writes) - batch + 1
			for len(writes) > 0 {
				manualUCIMust(t, db.Update(func(tx *bolt.Tx) error {
					for _, write := range writes[:batch] {
						if err := write(tx.Bucket(bucket)); err != nil {
							return err
						}
					}
					return nil
				}))
				writes, batch = writes[batch:], 1
			}
			if bpiForward {
				manualUCIMust(t, db.Update(func(tx *bolt.Tx) error {
					return tx.Bucket(selected).Put(group, []byte{})
				}))
				wantDiff = 335 // 1 offset + 111*3 replacement writes + 1 selected.
			}

			manualUCIMust(t, db.View(func(current *bolt.Tx) error {
				if diff := current.ID() - previous.ID(); diff != wantDiff {
					t.Fatalf("fixture tx diff = %d, want %d", diff, wantDiff)
				}
				if len(tc.reuse) != 0 {
					for _, snapshot := range []*bolt.Tx{previous, current} {
						tail, ok := shutdownPoolEnd(snapshot.Bucket(bucket), prefix, archivedPosition(snapshot))
						if !ok || tail != ip(last) {
							t.Fatalf("fixture tx %d: invalid paired pool or wrong tail (%v, %t), want %v", snapshot.ID(), tail, ok, ip(last))
						}
					}
				}
				network := prefix
				if tc.name == "foreign prefix" {
					network = netip.MustParsePrefix("198.19.0.1/16")
				}
				got, ok := shutdownReuseCursor(previous, current, network)
				if ok != want.IsValid() || ok && got != want {
					t.Fatalf("shutdownReuseCursor() = (%v, %t), want (%v, %t)", got, ok, want, want.IsValid())
				}
				if tc.name == "BPI" {
					if _, ok := shutdownReuseCursor(current, current, network); ok {
						t.Fatal("shutdownReuseCursor accepted a single snapshot")
					}
				}
				return nil
			}))
		})
	}
}
