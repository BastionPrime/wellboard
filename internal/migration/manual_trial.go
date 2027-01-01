package migration

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
	"golang.org/x/sys/unix"
)

func trialTag(keyDir, pin, digest string) ([]byte, error) {
	if !validReceiptHash(pin) || !validReceiptHash(digest) {
		return nil, ErrSnapshot
	}
	key, err := manualKey(filepath.Join(keyDir, "uci.key"))
	if err != nil {
		return nil, err
	}
	defer clear(key)
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("wellboard/manual-trial/v1\x00" + keyDir + "\x00" + pin + "\x00" + digest))
	return mac.Sum(nil), nil
}

func trialTree(parent, name string) (manualTree, error) {
	if !manualUCIDir(parent) || !privateDir(filepath.Join(parent, name)) {
		return nil, ErrManualTreeChanged
	}
	dir, err := os.OpenFile(parent, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, ErrSnapshot
	}
	defer dir.Close()
	tree := manualTree{}
	left := int64(manualTreeBytes)
	if err := tree.visit(dir, name, "wellboard", &left); err != nil {
		return nil, err
	}
	return tree, nil
}

const trialSources = "trial-sources.json"
const trialCore = "trial-core.sha256"

// The first Core configuration and the bootstrap profile are different objects.
func RecordTrialCore(stage, digest string) error {
	if !privateDir(stage) || filepath.Base(stage) != "candidate-routes" || !validReceiptHash(digest) {
		return ErrSnapshot
	}
	return write104(filepath.Join(stage, trialCore), []byte(digest))
}

func trialCoreSHA(dir string, tree manualTree) (string, error) {
	item := tree["wellboard/"+trialCore]
	if item.Mode != 0600 || item.Size != 64 {
		return "", ErrManualTreeChanged
	}
	raw, err := readLegacy(filepath.Join(dir, trialCore), 64, true)
	if err != nil || store.Digest(raw) != item.Digest || !validReceiptHash(string(raw)) {
		return "", ErrManualTreeChanged
	}
	return string(raw), nil
}

func RecordTrialSources(stage string, pins map[string]string) error {
	if !privateDir(stage) || filepath.Base(stage) != "candidate-routes" || pins == nil {
		return ErrSnapshot
	}
	for _, digest := range pins {
		if !validReceiptHash(digest) {
			return ErrSnapshot
		}
	}
	raw, err := json.Marshal(pins)
	if err != nil || len(raw) > 1<<20 {
		return ErrSnapshot
	}
	return write104(filepath.Join(stage, trialSources), raw)
}

func verifiedTrialSources(dir string, tree manualTree, profileDigest string) (map[string]string, bool) {
	item := tree["wellboard/"+trialSources]
	if item.Mode != 0600 || item.Size <= 0 || item.Size > 1<<20 {
		return nil, false
	}
	raw, err := readLegacy(filepath.Join(dir, trialSources), 1<<20, true)
	if err != nil || store.Digest(raw) != item.Digest {
		return nil, false
	}
	var pins map[string]string
	if json.Unmarshal(raw, &pins) != nil || pins == nil {
		return nil, false
	}
	canonical, err := json.Marshal(pins)
	if err != nil || !bytes.Equal(canonical, raw) {
		return nil, false
	}
	for _, hash := range pins {
		entry := tree["wellboard/profiles/"+hash]
		if !validReceiptHash(hash) || entry.Mode != 0600 || entry.Digest != hash || hash == profileDigest {
			return nil, false
		}
	}
	return pins, true
}

// Reconstruct the sealed input in memory. Keep the manager's first profile,
// journal and any validated subscription identity intact on rollback.
func beforeTrialBootstrap(root, dir string, tree manualTree) (manualTree, bool) {
	read := func(name string, limit int64) ([]byte, bool) {
		item := tree["wellboard/"+name]
		if item.Mode != 0600 || item.Size <= 0 || item.Size > limit {
			return nil, false
		}
		data, err := readLegacy(filepath.Join(dir, name), limit, true)
		return data, err == nil && int64(len(data)) == item.Size && store.Digest(data) == item.Digest
	}
	baseline, ok := read("baseline.json", 524288)
	if !ok {
		return nil, false
	}
	defer clear(baseline)
	var profile model.Profile
	if !model.StrictJSON(baseline, &profile) || profile.Validate() != nil || profile.Revision != 1 || !profile.Standalone() {
		return nil, false
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(baseline, &fields) != nil {
		return nil, false
	}
	canonical, err := json.Marshal(fields)
	if err != nil {
		return nil, false
	}
	defer clear(canonical)
	digest := store.Digest(canonical)
	object := "wellboard/profiles/" + digest
	if tree[object] != (manualTreeEntry{Mode: 0600, Size: int64(len(canonical)), Digest: digest}) {
		return nil, false
	}
	pins, ok := verifiedTrialSources(dir, tree, digest)
	if !ok {
		return nil, false
	}
	original := maps.Clone(tree)
	delete(original, object)
	const journal = "profiles/journal.json"
	if _, exists := tree["wellboard/"+journal]; !exists {
		return original, true
	}
	data, ok := read(journal, 1<<20)
	if !ok {
		return nil, false
	}
	defer clear(data)
	var got store.Journal
	if json.Unmarshal(data, &got) != nil || len(got.History) != 1 {
		return nil, false
	}
	at := got.History[0].At
	if at.IsZero() || at.Location() != time.UTC {
		return nil, false
	}
	expected := store.Journal{Result: "COMMITTED", History: []store.Snapshot{{ID: profile.ID, Schema: profile.SchemaVersion, Revision: profile.Revision, At: at, Reason: "apply", Initiator: "rpcd", Digest: digest, Sources: pins}}}
	raw, err := json.Marshal(expected)
	if err != nil {
		return nil, false
	}
	expected.Checksum = store.Digest(raw)
	raw, err = json.Marshal(expected)
	if err != nil || !bytes.Equal(raw, data) {
		return nil, false
	}
	delete(original, "wellboard/"+journal)
	if item, exists := tree["wellboard/hwid"]; exists {
		if !scheduledTrialHWID(root, dir, profile, item) {
			return nil, false
		}
		delete(original, "wellboard/hwid")
	}
	return original, true
}

func stageTrialProfile(source, keyDir, pin string, guard func() error) error {
	if guard == nil || !validReceiptHash(pin) || !privateDir(keyDir) || !privateDir(source) || filepath.Base(source) != "candidate-routes" || guard() != nil {
		return ErrSnapshot
	}
	tree, err := trialTree(filepath.Dir(source), filepath.Base(source))
	if err != nil {
		return err
	}
	delete(tree, "wellboard/routes.json")
	if _, ok := verifiedTrialSources(source, tree, ""); !ok {
		return ErrSnapshot
	}
	if _, exists := tree["wellboard/"+trialCore]; exists {
		if _, err := trialCoreSHA(source, tree); err != nil {
			return err
		}
	}
	if _, exists := tree["wellboard/profiles/journal.json"]; exists {
		return ErrSnapshot
	}
	for _, name := range []string{"baseline.json", "network.json", "network-site.json"} {
		file := tree["wellboard/"+name]
		if file.Mode != 0600 || file.Size <= 0 {
			return ErrSnapshot
		}
	}
	for _, name := range []string{"profiles", "sources"} {
		if tree["wellboard/"+name].Mode != os.ModeDir|0700 {
			return ErrSnapshot
		}
	}
	if !tree.fitsAt(keyDir, false) {
		return ErrSnapshot
	}
	stage, err := os.MkdirTemp(keyDir, ".trial-")
	if err != nil {
		return ErrSnapshot
	}
	defer func() {
		if stage != "" {
			os.RemoveAll(stage)
		}
	}()
	names := make([]string, 0, len(tree))
	for path := range tree {
		names = append(names, path)
	}
	sort.Strings(names)
	for _, path := range names {
		rel := strings.TrimPrefix(path, "wellboard/")
		if path == "wellboard" {
			rel = ""
		}
		item := tree[path]
		dst := filepath.Join(stage, "data", rel)
		if item.Mode.IsDir() {
			if item.Mode != os.ModeDir|0700 || os.Mkdir(dst, 0700) != nil {
				return ErrSnapshot
			}
			continue
		}
		if item.Mode != 0600 || !(rel == trialCore || rel == trialSources || strings.HasPrefix(rel, "profiles/") || strings.HasPrefix(rel, "sources/") || rel == "baseline.json" || rel == "network.json" || rel == "network-site.json") {
			return ErrSnapshot
		}
		digest, err := copyRecovery104(filepath.Join(source, rel), dst, item.Size, 0600)
		if err != nil || digest != item.Digest {
			return ErrManualTreeChanged
		}
	}
	for i := len(names) - 1; i >= 0; i-- {
		if tree[names[i]].Mode.IsDir() && sync104(filepath.Join(stage, "data", strings.TrimPrefix(strings.TrimPrefix(names[i], "wellboard"), "/"))) != nil {
			return ErrSnapshot
		}
	}
	saved, err := trialTree(stage, "data")
	if err != nil || !maps.Equal(tree, saved) {
		return ErrManualTreeChanged
	}
	tag, err := trialTag(keyDir, pin, manualReturnDigest(saved))
	if err != nil || write104(filepath.Join(stage, "tag"), tag) != nil || sync104(stage) != nil || guard() != nil {
		return ErrSnapshot
	}
	if unix.Renameat2(unix.AT_FDCWD, stage, unix.AT_FDCWD, filepath.Join(keyDir, "trial-"+pin), unix.RENAME_NOREPLACE) != nil {
		return ErrSnapshot
	}
	stage = ""
	if sync104(keyDir) != nil {
		return ErrSnapshotPublished
	}
	return nil
}

func verifyRunningTrial(root, keyDir, pin string, coreSHA *string) error {
	return verifyPublishedTrial(root, keyDir, pin, true, coreSHA)
}

func verifyPublishedTrial(root, keyDir, pin string, running bool, coreSHA *string) error {
	if !validReceiptHash(pin) || !privateDir(keyDir) {
		return ErrSnapshot
	}
	slot := filepath.Join(keyDir, "trial-"+pin)
	if !privateDir(slot) {
		return ErrSnapshot
	}
	parked, err := trialTree(slot, "data")
	if err != nil || len(parked) != 1 {
		return ErrManualTreeChanged
	}
	if _, err := os.Lstat(filepath.Join(slot, parkedClient104)); !errors.Is(err, os.ErrNotExist) {
		return ErrAPKConfigConflict
	}
	live, err := trialTree(filepath.Join(root, "etc"), "wellboard")
	if err != nil {
		return err
	}
	if _, ok := live["wellboard/profiles/journal.json"]; ok != running {
		return ErrManualTreeChanged
	}
	original := live
	if running {
		var ok bool
		original, ok = beforeTrialBootstrap(root, filepath.Join(root, "etc/wellboard"), live)
		if !ok {
			return ErrManualTreeChanged
		}
	}
	tag, err := trialTag(keyDir, pin, manualReturnDigest(original))
	if err != nil {
		return err
	}
	saved, err := readLegacy(filepath.Join(slot, "tag"), sha256.Size, true)
	if err != nil || !hmac.Equal(tag, saved) {
		return ErrManualTreeChanged
	}
	digest, err := trialCoreSHA(filepath.Join(root, "etc/wellboard"), live)
	if err != nil {
		return err
	}
	if coreSHA != nil {
		*coreSHA = digest
	}
	return nil
}

// The empty package directory and staged profile swap places atomically. Keep
// the rejected profile under the transaction's private key directory on rollback.
func exchangeManualTrial(root, keyDir, pin string, publish bool, guard func() error) error {
	if guard == nil || !validReceiptHash(pin) || !privateDir(keyDir) || guard() != nil {
		return ErrSnapshot
	}
	slot := filepath.Join(keyDir, "trial-"+pin)
	if _, err := os.Lstat(slot); !publish && errors.Is(err, os.ErrNotExist) {
		live, err := trialTree(filepath.Join(root, "etc"), "wellboard")
		if err != nil || len(live) != 1 {
			return ErrManualTreeChanged
		}
		return guard()
	}
	if !privateDir(slot) {
		return ErrSnapshot
	}
	want, err := readLegacy(filepath.Join(slot, "tag"), sha256.Size, true)
	if err != nil || len(want) != sha256.Size {
		return ErrSnapshot
	}
	etc := filepath.Join(root, "etc")
	if !manualUCIDir(etc) {
		return ErrSnapshot
	}
	parent, err := os.OpenFile(etc, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return ErrSnapshot
	}
	defer parent.Close()
	if unix.Flock(int(parent.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		return ErrRollbackExists
	}
	state := func() (bool, error) {
		held, err := parent.Stat()
		if err != nil {
			return false, ErrSnapshot
		}
		now, err := os.Lstat(etc)
		if err != nil || !os.SameFile(held, now) {
			return false, ErrSnapshot
		}
		live, err := trialTree(etc, "wellboard")
		if err != nil {
			return false, err
		}
		parked, err := trialTree(slot, "data")
		if err != nil {
			return false, err
		}
		authentic := func(tree manualTree) bool {
			tag, err := trialTag(keyDir, pin, manualReturnDigest(tree))
			return err == nil && hmac.Equal(tag, want)
		}
		matches := func(dir string, tree manualTree) bool {
			if publish {
				return authentic(tree)
			}
			if !matchTrialReturnIdentity(dir, keyDir, pin, tree) {
				return false
			}
			if authentic(tree) {
				return true
			}
			original, ok := beforeTrialBootstrap(root, dir, tree)
			return ok && authentic(original)
		}
		switch {
		case len(live) == 1 && matches(filepath.Join(slot, "data"), parked):
			return false, nil
		case len(parked) == 1 && matches(filepath.Join(etc, "wellboard"), live):
			return true, nil
		default:
			return false, ErrManualTreeChanged
		}
	}
	if err := guard(); err != nil {
		return err
	}
	current, err := state()
	if err != nil {
		return err
	}
	if current != publish {
		if err := exchange104(parent, slot); err != nil {
			return err
		}
	}
	if err := guard(); err != nil {
		return err
	}
	current, err = state()
	if err != nil || current != publish {
		return ErrManualTreeChanged
	}
	if parent.Sync() != nil || sync104(slot) != nil {
		return ErrSnapshotPublished
	}
	return nil
}
