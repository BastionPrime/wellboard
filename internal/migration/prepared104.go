package migration

import (
	"path/filepath"
	"sync/atomic"

	"github.com/wellboard/wellboard/internal/backup"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
)

// PreparedSwitch104 holds a single-use archive snapshot. Close discards it.
type PreparedSwitch104 struct {
	data *atomic.Pointer[preparedData104]
}

type preparedData104 struct {
	archive, live, receipt, archiveDigest, receiptDigest string
	liveDigest                                           string
	bundle                                               backup.Bundle
	files                                                map[string][]byte
}

func PrepareSwitch104(archive, live string, password []byte) (*PreparedSwitch104, error) {
	if archive != PreparedArchive104 || live != "/etc/wellboard" {
		return nil, ErrSnapshot
	}
	receipt := filepath.Join(Recovery104, "receipt.json")
	raw, err := readLegacy(receipt, 1024, true)
	if err != nil || VerifyRecovery104() != nil || upgradeMounts104("/") != nil {
		return nil, ErrSnapshot
	}
	return prepareSwitch104(archive, live, receipt, raw, password)
}

func prepareSwitch104(archive, live, receipt string, receiptRaw, password []byte) (*PreparedSwitch104, error) {
	var record recoveryRecord104
	if !restorePassword104(password) || !privateDir(filepath.Dir(archive)) || filepath.Clean(archive) != archive ||
		!model.StrictJSON(receiptRaw, &record) || !record.Services.valid() || record.Archive == "" {
		return nil, ErrSnapshot
	}
	raw, err := readLegacy(archive, maxArchive104, true)
	if err != nil || len(raw) == 0 {
		return nil, ErrSnapshot
	}
	defer clear(raw)
	current, err := legacyDigest104(live)
	digest := store.Digest(raw)
	if err != nil || store.Digest([]byte(current+digest)) != record.Archive {
		return nil, ErrSnapshot
	}
	p := &preparedData104{archive: archive, live: live, receipt: receipt, archiveDigest: digest, receiptDigest: store.Digest(receiptRaw), liveDigest: current}
	if p.verifyReceipt() != nil {
		return nil, ErrSnapshot
	}
	p.bundle, err = backup.Open(raw, password)
	if err != nil {
		clearBundle104(p.bundle)
		return nil, ErrSnapshot
	}
	p.files, err = unpack104(p.bundle)
	bound, digestErr := digest104(p.bundle)
	if err != nil || digestErr != nil || bound != current {
		clearBundle104(p.bundle)
		return nil, ErrSnapshot
	}
	token := &PreparedSwitch104{data: new(atomic.Pointer[preparedData104])}
	token.data.Store(p)
	return token, nil
}

func (p *preparedData104) verifyReceipt() error {
	raw, err := readLegacy(p.receipt, 1024, true)
	if err != nil || store.Digest(raw) != p.receiptDigest {
		return ErrSnapshot
	}
	return nil
}

func (p *preparedData104) verify(archive, live string) error {
	if archive != p.archive || live != p.live || !privateDir(filepath.Dir(archive)) || !privateDir(filepath.Dir(p.receipt)) {
		return ErrSnapshot
	}
	raw, err := readLegacy(archive, maxArchive104, true)
	defer clear(raw)
	if err != nil || store.Digest(raw) != p.archiveDigest {
		return ErrSnapshot
	}
	return p.verifyReceipt()
}

func (p *PreparedSwitch104) Check() error {
	if p == nil || p.data == nil {
		return ErrSnapshot
	}
	data := p.data.Load()
	if data == nil || data.verify(data.archive, data.live) != nil {
		return ErrSnapshot
	}
	current, err := legacyDigest104(data.live)
	if err != nil || current != data.liveDigest || p.data.Load() != data {
		return ErrSnapshot
	}
	return nil
}

func (p *PreparedSwitch104) take() *preparedData104 {
	if p == nil || p.data == nil {
		return nil
	}
	return p.data.Swap(nil)
}

func (p *PreparedSwitch104) Close() {
	if data := p.take(); data != nil {
		clearBundle104(data.bundle)
	}
}

func (n NikkiSources104) SwitchPrepared104(token *PreparedSwitch104, archive, live string, prepare func(string, model.Profile) error, off func() error) (Inventory104, error) {
	return switchPrepared104(token, archive, live, prepare, off, &n)
}

func switchPrepared104(token *PreparedSwitch104, archive, live string, prepare func(string, model.Profile) error, off func() error, feeds *NikkiSources104) (Inventory104, error) {
	data := token.take()
	if data == nil {
		return Inventory104{}, ErrSnapshot
	}
	defer clearBundle104(data.bundle)
	if archive != data.archive || live != data.live {
		return Inventory104{}, ErrSnapshot
	}
	if feeds != nil && (feeds.loaded == nil || live != "/etc/wellboard" || feeds.checkParked("/etc") != nil) {
		return Inventory104{}, ErrNikkiSources104
	}
	return switch104(archive, live, nil, prepare, off, feeds, data)
}
