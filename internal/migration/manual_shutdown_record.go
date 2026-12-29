package migration

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

const (
	shutdownFile    = "shutdown.wbk"
	shutdownProduct = "wellboard-manual-shutdown-v1"
)

// TrackShutdown in the sealed journal makes this record mandatory once active,
// including when the Manager exited without appending anything.
type manualShutdown struct {
	Journal, Pin  string
	Before, After manualTreeEntry
	Line          string
	CacheFrom     string `json:",omitempty"`
	CacheTo       string `json:",omitempty"`
	CachePatch    string `json:",omitempty"`
}

func (s manualShutdown) validAppend() bool {
	return validShutdownLine(s.Line) && s.Before.Size > 0 && s.Before.Size < manualTreeBytes &&
		s.After.Size == s.Before.Size+int64(len(s.Line)) && s.After.Size <= manualTreeBytes &&
		s.After.Mode == s.Before.Mode && (s.Before.Mode == 0600 || s.Before.Mode == 0644) &&
		validReceiptHash(s.Before.Digest) && validReceiptHash(s.After.Digest) && s.Before.Digest != s.After.Digest
}

func (s manualShutdown) validRecord(_ string, product string) bool {
	if product != shutdownProduct || !validReceiptHash(s.Journal) || !validReceiptHash(s.Pin) {
		return false
	}
	if s.Line == "" {
		return !s.hasCache() && s.Before == (manualTreeEntry{}) && s.After == (manualTreeEntry{})
	}
	return s.validAppend() && (!s.hasCache() || s.validCache())
}

func readShutdown(j manualJournal, key string) (manualShutdown, error) {
	var empty manualShutdown
	path := filepath.Join(key, shutdownFile)
	if !j.TrackShutdown && keepMissing(path) {
		return empty, nil
	}
	pins := refreshPins{}
	if !j.TrackShutdown || !j.Services.WellBoard || !j.Services.Valid() || pins.add(path) != nil || pins.add(filepath.Join(key, "journal.wbk")) != nil {
		return empty, ErrSnapshot
	}
	s, err := readManualRecord[manualShutdown](key, shutdownProduct, shutdownFile)
	if err != nil || s.Pin != j.Pin || s.hasCache() && !j.Services.Nikki {
		return empty, ErrSnapshot
	}
	digest, err := manualJournalDigest(key)
	if err != nil || digest != s.Journal || !pins.valid() {
		return empty, ErrSnapshot
	}
	return s, nil
}

func pinShutdown(j manualJournal, key string, check func() error) (func() error, error) {
	pins := refreshPins{}
	path := filepath.Join(key, shutdownFile)
	if check == nil || j.TrackShutdown && pins.add(path) != nil {
		return nil, ErrSnapshot
	}
	if _, err := readShutdown(j, key); err != nil {
		return nil, err
	}
	guard := func() error {
		if err := check(); err != nil {
			return err
		}
		if !pins.valid() || !j.TrackShutdown && !keepMissing(path) {
			return ErrSnapshot
		}
		return nil
	}
	return guard, guard()
}

func restartPairRules(j manualJournal, key string, resuming bool) (manualPairRules, error) {
	var rules manualPairRules
	if resuming {
		rules.resume = &j.Services
		// An interrupted stop may precede the publication of shutdown.wbk.
		if keepMissing(filepath.Join(key, shutdownFile)) {
			return rules, nil
		}
	}
	change, err := readShutdown(j, key)
	rules.change = change
	return rules, err
}

func returnShutdown(etc, archive, key, scratch string) (manualShutdown, error) {
	var empty manualShutdown
	if keepMissing(filepath.Join(key, "journal.wbk")) && keepMissing(filepath.Join(key, shutdownFile)) {
		return empty, nil
	}
	j, err := readManualJournal(key)
	if err != nil || filepath.Join(j.Root, "etc") != etc || j.Archive != archive || j.Scratch != scratch {
		return empty, ErrSnapshot
	}
	return readShutdown(j, key)
}

func sealStoppedOrigin(j manualJournal, rec manualActive, stopped func() error, verify func(manualPairRules, func() error) error) error {
	if stopped == nil || verify == nil || !j.validRecord(rec.KeyDir, journalProduct) || stopped() != nil {
		return ErrSnapshot
	}
	key := rec.KeyDir
	if !j.TrackShutdown {
		if !keepMissing(filepath.Join(key, shutdownFile)) {
			return ErrSnapshot
		}
		if err := verify(manualPairRules{}, stopped); err != nil {
			return err
		}
		return stopped()
	}
	dir, err := keepBootOpen(key, true)
	if err != nil {
		return err
	}
	defer dir.Close()
	if unix.Flock(int(dir.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		return ErrRollbackExists
	}
	pins := refreshPins{}
	log := filepath.Join(j.Root, "etc", legacyManagerLog)
	absent := keepMissing(log)
	for _, path := range []string{
		filepath.Dir(log), filepath.Join(key, "journal.wbk"), filepath.Join(key, "uci.key"), filepath.Join(key, "services.wbk"),
		filepath.Join(j.Archive, "data.wbk"), filepath.Join(j.Archive, "uci.wbk"),
	} {
		if pins.add(path) != nil {
			return ErrSnapshot
		}
	}
	if !absent && pins.add(log) != nil {
		return ErrSnapshot
	}
	etc := filepath.Join(j.Root, "etc")
	cache := filepath.Join(etc, shutdownCachePath)
	trackCache := j.Services.Nikki && !absent && !keepMissing(cache)
	if trackCache {
		for _, path := range []string{filepath.Join(etc, "nikki"), filepath.Dir(cache), cache, filepath.Join(etc, "nikki/run/config.yaml")} {
			if pins.add(path) != nil {
				return ErrManualTreeChanged
			}
		}
	}
	guard := func() error {
		if err := stopped(); err != nil {
			return err
		}
		if !keepBootSameDir(dir, true) || !pins.valid() || absent && !keepMissing(log) {
			return ErrManualTreeChanged
		}
		return nil
	}
	digest, err := manualJournalDigest(key)
	if err != nil || digest != rec.Journal {
		return ErrSnapshot
	}
	change := manualShutdown{Journal: digest, Pin: j.Pin}
	if err := verify(manualPairRules{capture: &change, cache: trackCache}, guard); err != nil {
		return err
	}
	if err := guard(); err != nil {
		return err
	}
	if err := writeManualRecord(key, change, shutdownProduct, shutdownFile, sync104, guard); err != nil {
		return err
	}
	if got, e := readShutdown(j, key); e != nil || got != change {
		return ErrSnapshotPublished
	}
	return guard()
}

// Never append in place. A fresh extraction writes the combined bytes before
// publication. With an existing root, authenticate both digests without writing.
func (s manualShutdown) processLog(stream *treeStream, in io.Reader, stage string, extract bool) error {
	h := sha256.New()
	var out io.Writer = h
	var f *os.File
	if extract {
		var err error
		f, err = os.OpenFile(filepath.Join(stage, legacyManagerLog), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return ErrSnapshot
		}
		out = io.MultiWriter(h, f)
	}
	var result error
	if stream.copy(out, in, s.Before.Size, false) != nil || hex.EncodeToString(h.Sum(nil)) != s.Before.Digest {
		result = ErrSnapshot
	} else if n, err := io.WriteString(out, s.Line); err != nil || n != len(s.Line) || hex.EncodeToString(h.Sum(nil)) != s.After.Digest {
		result = ErrSnapshot
	}
	if f != nil {
		if result == nil && (f.Chmod(s.After.Mode) != nil || f.Sync() != nil) {
			result = ErrSnapshot
		}
		result = errors.Join(result, f.Close())
	}
	return result
}
