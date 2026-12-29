package migration

import (
	"crypto/sha256"
	"path/filepath"

	bolt "github.com/metacubex/bbolt"
)

// InspectClosedManualStop compares only the current, already closed pre-APK stop.
// The caller holds the installer, migration and procd locks throughout.
func InspectClosedManualStop(id string, read func() (ServicePIDs104, error), check func() error) (ManualStopReport, error) {
	return inspectStopStage(id, read, check, nil, nil, true)
}

// Counts only. The diagnostic must not expose cache keys, values or digests.
type ManualCacheDiff struct {
	CacheCompared       bool `json:"cache_compared,omitempty"`
	CacheTransactions   int  `json:"cache_transactions,omitempty"`
	CacheSelected       int  `json:"cache_selected,omitempty"`
	CacheSelectionDelta int  `json:"cache_selection_delta,omitempty"`
	CachePoolStateDelta int  `json:"cache_pool_state_delta,omitempty"`
	CachePoolDataDelta  int  `json:"cache_pool_data_delta,omitempty"`
	CacheOtherDelta     int  `json:"cache_other_delta,omitempty"`
	CacheBucketDelta    int  `json:"cache_bucket_delta,omitempty"`
}

type cacheRow struct {
	bucket string
	key    [sha256.Size]byte
}

type cacheValue struct {
	digest [sha256.Size]byte
	cursor bool
}

type cacheInventory struct {
	tx      int
	buckets map[string]uint64
	rows    map[cacheRow]cacheValue
}

func cacheInventoryAt(root string) (cacheInventory, error) {
	var snapshot cacheInventory
	_, err := inspectSelectorCopy(root, nil, func(tx *bolt.Tx) error {
		snapshot = cacheInventory{tx.ID(), make(map[string]uint64), make(map[cacheRow]cacheValue)}
		return tx.ForEach(func(name []byte, b *bolt.Bucket) error {
			if b == nil || len(name) == 0 || len(name) > 128 || len(snapshot.buckets) >= 64 {
				return ErrNikkiRules104
			}
			label := string(name)
			if _, ok := snapshot.buckets[label]; ok {
				return ErrNikkiRules104
			}
			snapshot.buckets[label] = b.Sequence()
			return b.ForEach(func(k, v []byte) error {
				if v == nil || len(k) == 0 || len(snapshot.rows) >= 131072 {
					return ErrNikkiRules104
				}
				key := cacheRow{label, sha256.Sum256(k)}
				if _, ok := snapshot.rows[key]; ok {
					return ErrNikkiRules104
				}
				cursor := (label == "fakeip" || label == "fakeip6") && (string(k) == "key-offset-fake-ip" || string(k) == "key-cycle-fake-ip")
				snapshot.rows[key] = cacheValue{sha256.Sum256(v), cursor}
				return nil
			})
		})
	})
	if err != nil || snapshot.buckets == nil {
		return cacheInventory{}, ErrNikkiRules104
	}
	return snapshot, nil
}

func compareCacheCopies(temp string) (ManualCacheDiff, error) {
	var diff ManualCacheDiff
	before, err := cacheInventoryAt(filepath.Join(temp, "restored"))
	if err != nil {
		return diff, err
	}
	after, err := cacheInventoryAt(filepath.Join(temp, "current", "restored"))
	if err != nil {
		return diff, err
	}
	diff.CacheCompared = true
	diff.CacheTransactions = after.tx - before.tx
	for name, seq := range before.buckets {
		if current, ok := after.buckets[name]; !ok || current != seq {
			diff.CacheBucketDelta++
		}
	}
	for name := range after.buckets {
		if _, ok := before.buckets[name]; !ok {
			diff.CacheBucketDelta++
		}
	}
	count := func(k cacheRow, v cacheValue) {
		switch k.bucket {
		case "selected":
			diff.CacheSelectionDelta++
		case "fakeip", "fakeip6":
			if v.cursor {
				diff.CachePoolStateDelta++
			} else {
				diff.CachePoolDataDelta++
			}
		default:
			diff.CacheOtherDelta++
		}
	}
	for k, v := range before.rows {
		if got, ok := after.rows[k]; !ok || got != v {
			count(k, v)
		}
	}
	for k, v := range after.rows {
		if k.bucket == "selected" {
			diff.CacheSelected++
		}
		if _, ok := before.rows[k]; !ok {
			count(k, v)
		}
	}
	return diff, nil
}
