package migration

import (
	"bytes"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"

	bolt "github.com/metacubex/bbolt"
	"github.com/wellboard/wellboard/internal/store"
)

// Only the pre-stop verifier produces this evidence. Neither a CLI argument
// nor a row from the stopped database can choose an intermediate position.
type shutdownHistory struct {
	position netip.Addr
	cache    manualTreeEntry
	config   manualTreeEntry
	pins     refreshPins
	proof    string
	digest   string
}

func (h *shutdownHistory) valid() bool {
	if h == nil || !h.position.IsValid() {
		return true
	}
	if len(h.pins) == 0 || !h.pins.valid() {
		return false
	}
	if h.proof == "" {
		return h.digest == ""
	}
	data, err := readLegacy(h.proof, journalLimit, true)
	defer clear(data)
	return err == nil && store.Digest(data) == h.digest && h.pins.valid()
}

func (h *shutdownHistory) prepare(archive, key, root string) error {
	*h = shutdownHistory{}
	base := filepath.Dir(archive)
	id := strings.TrimPrefix(filepath.Base(archive), "wb-archive-")
	control := filepath.Join(base, "control")
	if !validManualBackupID(id) || archive != filepath.Join(base, "wb-archive-"+id) || key != filepath.Join(base, "wb-keys-"+id) || !privateDir(control) || !refreshMarker(filepath.Join(control, "prepared"), id) {
		return ErrSnapshot
	}
	pins := refreshPins{}
	if pins.add(control) != nil || pins.add(filepath.Join(archive, "data.wbk")) != nil {
		return ErrSnapshot
	}
	old, err := previousShutdownKey(control, key, pins)
	if err != nil || old == "" {
		return err
	}
	prev, err := readManualJournal(old)
	if err != nil {
		return ErrSnapshot
	}
	prevID := strings.TrimPrefix(filepath.Base(old), "wb-keys-")
	slot, scratch := manualInstallDirs(control, prevID)
	if prev.Archive != filepath.Join(base, "wb-archive-"+prevID) || prev.Slot != slot || prev.Scratch != scratch || prev.Receipt != filepath.Join(base, "wb-receipt-"+prevID) {
		return ErrSnapshot
	}
	services, err := savedManualServices(key)
	if err != nil {
		return ErrSnapshot
	}
	if !prev.TrackShutdown || !prev.Services.Nikki || prev.Services != services {
		return nil
	}
	for _, path := range []string{prev.Archive, filepath.Join(prev.Archive, "data.wbk"), filepath.Join(prev.Archive, "uci.wbk"), filepath.Join(old, "uci.key"), filepath.Join(old, "services.wbk")} {
		if pins.add(path) != nil {
			return ErrSnapshot
		}
	}
	var change manualShutdown
	proof := filepath.Join(old, shutdownFile)
	var digest string
	if !keepMissing(proof) {
		if pins.add(proof) != nil {
			return ErrSnapshot
		}
		data, err := readLegacy(proof, journalLimit, true)
		if err != nil {
			return ErrSnapshot
		}
		digest = store.Digest(data)
		clear(data)
		change, err = readShutdown(prev, old)
		if err != nil {
			return ErrSnapshot
		}
	} else if !keepMissing(filepath.Join(old, "trial-"+prev.Pin)) {
		return ErrSnapshot
	}
	if !pins.valid() {
		return ErrManualTreeChanged
	}
	if err := h.comparePrevious(root, prev.Archive, old, pins, change); err != nil {
		return err
	}
	if h.position.IsValid() && digest != "" {
		h.proof, h.digest = proof, digest
	}
	if !h.valid() {
		*h = shutdownHistory{}
		return ErrManualTreeChanged
	}
	return nil
}

// A refresh retires an open backup too. Only a closed operation establishes
// the restart boundary. Never fall back to an older match on a tie or error.
func previousShutdownKey(control, current string, pins refreshPins) (string, error) {
	entries, err := os.ReadDir(control)
	if err != nil || len(entries) > manualTreeEntries {
		return "", ErrSnapshot
	}
	base := filepath.Dir(control)
	var latest string
	var when int64
	ambiguous := false
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, "closed-") || name == filepath.Base(manualClosedPath(control, current)) {
			continue
		}
		path := filepath.Join(control, name)
		if !entry.Type().IsRegular() || pins.add(path) != nil {
			return "", ErrSnapshot
		}
		marker := pins[path]
		stamp := marker.changed.Nano()
		if stamp > when {
			latest, when, ambiguous = name, stamp, false
		} else if stamp == when {
			ambiguous = true
		}
	}
	if ambiguous {
		return "", ErrSnapshot
	}
	if latest == "" {
		return "", nil
	}
	id := strings.TrimPrefix(filepath.Base(current), "wb-keys-")
	currentFile := filepath.Join(base, "wb-archive-"+id, "data.wbk")
	now := pins[currentFile]
	if when <= 0 || when >= now.changed.Nano() {
		return "", ErrSnapshot
	}
	rec, err := readManualMarker(control, latest)
	old := strings.TrimPrefix(filepath.Base(rec.KeyDir), "wb-keys-")
	if err != nil || !validManualBackupID(old) || old == id || rec.KeyDir != filepath.Join(base, "wb-keys-"+old) || manualClosedPath(control, rec.KeyDir) != filepath.Join(control, latest) {
		return "", ErrSnapshot
	}
	retired := filepath.Join(control, "retired-"+old)
	for _, p := range []string{retired, rec.KeyDir, filepath.Join(rec.KeyDir, "journal.wbk")} {
		if pins.add(p) != nil {
			return "", ErrSnapshot
		}
	}
	archived := pins[retired]
	if !refreshMarker(retired, old) || archived.changed.Nano() < when || archived.changed.Nano() >= now.changed.Nano() {
		return "", ErrSnapshot
	}
	if again, err := readManualMarker(control, latest); err != nil || again != rec || !pins.valid() {
		return "", ErrSnapshot
	}
	delete(pins, control) // staging this operation creates the stopping marker
	return rec.KeyDir, nil
}

func (h *shutdownHistory) comparePrevious(root, archive, key string, pins refreshPins, change manualShutdown) (result error) {
	tmp, err := os.MkdirTemp(filepath.Dir(root), ".history-*")
	if err != nil {
		return ErrSnapshot
	}
	defer func() {
		if os.RemoveAll(tmp) != nil {
			*h = shutdownHistory{}
			result = ErrSnapshot
		}
	}()
	old := filepath.Join(tmp, "restored")
	report, err := restoreManualPair(archive, key, old)
	if errors.Is(err, ErrUpgradeSpace104) {
		return err
	}
	if err != nil || !report.RestoreVerified || report.InstallAuthorized || !pins.valid() {
		return ErrManualStopArchive
	}
	return h.compareCopies(old, root, pins, change)
}

func (h *shutdownHistory) compareCopies(old, root string, pins refreshPins, change manualShutdown) error {
	const config = "nikki/run/config.yaml"
	before, err := scanManualTree(old)
	if err != nil {
		return err
	}
	now, err := scanManualTree(root)
	if err != nil {
		return err
	}
	if before[config] != now[config] || before[shutdownCachePath].Size <= 0 || now[shutdownCachePath].Size <= 0 || before[legacyManagerLog].Size <= 0 || now[legacyManagerLog].Size <= before[legacyManagerLog].Size {
		return nil
	}
	log, err := stopRuntimeFile(root, legacyManagerLog, now[legacyManagerLog], 8<<20)
	if err != nil {
		return err
	}
	defer clear(log)
	if change.Line != "" && (change.Before != before[legacyManagerLog] || change.After.Size > int64(len(log)) ||
		store.Digest(log[:change.After.Size]) != change.After.Digest || !bytes.Equal(log[change.Before.Size:change.After.Size], []byte(change.Line))) {
		return ErrManualStopArchive
	}
	var r ManualStopEvidence
	r.inspectRestartLog(log, before[legacyManagerLog])
	if !r.LogSequence && !r.LocalLogReplay {
		return nil
	}
	raw, err := stopRuntimeFile(root, config, now[config], 8<<20)
	if err != nil {
		return err
	}
	defer clear(raw)
	cfg, ok := shutdownConfig(raw)
	prefix, valid := cfg.network()
	if !ok || !valid {
		return nil
	}
	var target, initial, returned netip.Addr
	_, err = inspectSelectorCopy(old, nil, func(a *bolt.Tx) error {
		_, e := inspectSelectorCopy(root, nil, func(b *bolt.Tx) error {
			initial, returned = archivedPosition(a), archivedPosition(b)
			target, _ = shutdownReuseCursor(a, b, prefix)
			return nil
		})
		return e
	})
	if err != nil || !pins.valid() {
		return ErrManualTreeChanged
	}
	if change.hasCache() && !change.matchesReturnPosition(old, before[shutdownCachePath], prefix, initial, returned) {
		return ErrManualStopArchive
	}
	if target.IsValid() {
		*h = shutdownHistory{position: target, cache: now[shutdownCachePath], config: now[config], pins: pins}
	}
	return nil
}

func archivedPosition(tx *bolt.Tx) netip.Addr {
	if b := tx.Bucket([]byte("fakeip")); b != nil {
		addr, _ := netip.AddrFromSlice(b.Get([]byte("key-offset-fake-ip")))
		return addr
	}
	return netip.Addr{}
}

// The current archive's starting position must reproduce the sealed return
// from the preceding trial, independently of any later DNS allocations.
func (s manualShutdown) matchesReturnPosition(old string, before manualTreeEntry, prefix netip.Prefix, initial, returned netip.Addr) bool {
	if !initial.Is4() || !returned.Is4() || !prefix.Contains(returned) || returned.Less(initial) {
		return false
	}
	data, err := stopRuntimeFile(old, shutdownCachePath, before, manualSelectorCacheMax)
	if err != nil {
		return false
	}
	defer clear(data)
	var replay []byte
	if returned == initial {
		replay = replayShutdownOffset(data)
	} else {
		replay = replayShutdownPosition(data, prefix, returned)
	}
	defer clear(replay)
	return len(replay) == len(data) && s.applyCachePatch(data) && bytes.Equal(data, replay)
}
