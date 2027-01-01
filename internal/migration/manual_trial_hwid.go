package migration

import (
	"bytes"
	"encoding/hex"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"

	"github.com/wellboard/wellboard/internal/hwid"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
	"golang.org/x/sys/unix"
)

const trialHWIDBytes = hwid.HWIDLen + 1 + 64 + 1

type trialHWIDPin struct {
	path   string
	stamp  manualUCIStamp
	digest string
}

func pinTrialHWID(dir string) (trialHWIDPin, error) {
	p := trialHWIDPin{path: filepath.Join(dir, "hwid")}
	if !privateDir(dir) {
		return trialHWIDPin{}, ErrManualTreeChanged
	}
	if keepMissing(p.path) {
		return p, nil
	}
	stamp, err := refreshStamp(p.path)
	if err != nil {
		return trialHWIDPin{}, ErrManualTreeChanged
	}
	p.stamp = stamp
	raw, err := readLegacy(p.path, trialHWIDBytes, true)
	defer clear(raw)
	if err != nil || len(raw) != trialHWIDBytes {
		return trialHWIDPin{}, ErrManualTreeChanged
	}
	p.digest = store.Digest(raw)
	if !p.valid() {
		return trialHWIDPin{}, ErrManualTreeChanged
	}
	return p, nil
}

func (p trialHWIDPin) valid() bool {
	if p.digest == "" {
		return keepMissing(p.path)
	}
	current, err := refreshStamp(p.path)
	return err == nil && current == p.stamp
}

func trialLANMAC(root string) (string, bool) {
	f, err := os.OpenFile(filepath.Join(root, "sys/class/net/br-lan/address"), os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return "", false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	data, err := io.ReadAll(io.LimitReader(f, 19))
	if err != nil || len(data) != 18 || data[17] != '\n' {
		return "", false
	}
	mac, err := net.ParseMAC(string(data[:17]))
	if err != nil || len(mac) != 6 || mac[0]&1 != 0 || bytes.Equal(mac, make([]byte, 6)) || mac.String() != string(data[:17]) {
		return "", false
	}
	return mac.String(), true
}

// A first scheduled fetch creates hwid even if the provider is offline. Only
// this canonical, local record may accompany a committed, sealed first profile.
func scheduledTrialHWID(root, dir string, profile model.Profile, item manualTreeEntry) bool {
	if item.Mode != 0600 || item.Size != trialHWIDBytes || !validReceiptHash(item.Digest) {
		return false
	}
	path := filepath.Join(dir, "hwid")
	info, err := os.Lstat(path)
	if err != nil || info.Mode() != 0600 {
		return false
	}
	journal, err := os.Lstat(filepath.Join(dir, "profiles/journal.json"))
	if err != nil || info.ModTime().Before(journal.ModTime()) {
		return false
	}
	mac, ok := trialLANMAC(root)
	if !ok {
		return false
	}
	raw, err := readLegacy(path, trialHWIDBytes, true)
	defer clear(raw)
	if err != nil || len(raw) != trialHWIDBytes || store.Digest(raw) != item.Digest || raw[hwid.HWIDLen] != '\n' || raw[len(raw)-1] != '\n' {
		return false
	}
	encoded := raw[hwid.HWIDLen+1 : len(raw)-1]
	var salt [32]byte
	defer clear(salt[:])
	if n, err := hex.Decode(salt[:], encoded); err != nil || n != len(salt) || bytes.IndexAny(encoded, "ABCDEF") != -1 || hwid.ComputeHWID(mac, salt[:]) != string(raw[:hwid.HWIDLen]) {
		return false
	}
	vault := store.Vault{Root: filepath.Join(dir, "profiles")}
	for _, s := range profile.Subscriptions {
		if s.Enabled && s.AutoMinutes > 0 && vault.WithURL(profile.ID, s.URLRef, func(raw string) error {
			if !model.ValidSubscriptionURL(raw) {
				return ErrSnapshot
			}
			return nil
		}) == nil {
			return true
		}
	}
	return false
}

// During an installed rollback the decision follows the journal into the
// returned receipt. Check it on both sides of the directory exchange.
func matchTrialReturnIdentity(dir, key, pin string, tree manualTree) bool {
	entries, err := os.ReadDir(key)
	if err != nil {
		return false
	}
	var name string
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), manualKeepReturnReceipt) {
			continue
		}
		if name != "" {
			return false
		}
		name = entry.Name()
	}
	if name == "" {
		return true
	}
	journal, err := manualJournalDigest(key)
	if err != nil {
		return false
	}
	core, err := trialCoreSHA(dir, tree)
	if err != nil || name != manualKeepReturnReceipt+journal+"-"+core {
		return false
	}
	proof, err := keepFile(filepath.Join(key, name))
	if err != nil {
		return false
	}
	defer proof.Close()
	_, err = readKeepApproval(proof, manualActive{KeyDir: key, Journal: journal}, pin, core, tree["wellboard/hwid"].Digest, false)
	return err == nil
}
