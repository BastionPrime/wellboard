package migration

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/wellboard/wellboard/internal/hwid"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
	"github.com/wellboard/wellboard/internal/subscription"
)

const testTrialMAC = "02:00:00:00:00:41"

type offlineTrialFeed struct{ called bool }

func (f *offlineTrialFeed) Fetch(_ context.Context, _ string, device string, _ subscription.DeviceInfo) ([]byte, subscription.ResponseHeaders, error) {
	f.called = len(device) == hwid.HWIDLen
	return nil, subscription.ResponseHeaders{}, errors.New("synthetic offline feed")
}

func scheduledTrial(t *testing.T) (root, control, key, sha string, input ManualInstallInput) {
	t.Helper()
	root, control, key, sha, input = interruptedKeepProfile(t, func(source string, p *model.Profile) {
		v := store.Vault{Root: filepath.Join(source, "profiles")}
		d, err := v.BeginURLs(p.ID)
		manualUCIMust(t, err)
		ref, err := d.Put("https://feed.invalid/fixture")
		manualUCIMust(t, err)
		manualUCIMust(t, d.Commit())
		p.Subscriptions = []model.Subscription{{ID: "trial-sub", Name: "Trial", URLRef: ref, Enabled: true, AutoMinutes: 60}}
	})
	bridge := filepath.Join(root, "sys/class/net/br-lan")
	manualUCIMust(t, os.MkdirAll(bridge, 0755))
	manualUCIMust(t, os.WriteFile(filepath.Join(bridge, "address"), []byte(testTrialMAC+"\n"), 0444))
	return
}

func pollTrialFeed(t *testing.T, root string) {
	t.Helper()
	etc := filepath.Join(root, "etc")
	live := filepath.Join(etc, "wellboard")
	before, err := trialTree(etc, "wellboard")
	manualUCIMust(t, err)
	manualUCINotCreated(t, filepath.Join(live, "hwid"))
	raw, err := os.ReadFile(filepath.Join(live, "baseline.json"))
	manualUCIMust(t, err)
	var p model.Profile
	manualUCIMust(t, json.Unmarshal(raw, &p))
	f := &offlineTrialFeed{}
	u := subscription.Updater{Fetcher: f, HWIDManager: &hwid.Manager{Dir: live, Prod: true, MAC: testTrialMAC}, Device: &subscription.DeviceInfo{OS: "OpenWrt"}}
	v := store.Vault{Root: filepath.Join(live, "profiles")}
	if _, err := u.PrepareSource(context.Background(), v, p, "trial-sub"); !errors.Is(err, subscription.ErrSourceUnavailable) || !f.called {
		t.Fatal("expected first scheduled request with generated identity")
	}
	after, err := trialTree(etc, "wellboard")
	manualUCIMust(t, err)
	if item := after["wellboard/hwid"]; item.Mode != 0600 || item.Size != 98 {
		t.Fatal("generated identity missing")
	}
	delete(after, "wellboard/hwid")
	if !maps.Equal(before, after) {
		t.Fatal("poll changed other files")
	}
}

func TestResumeKeepFirstScheduledPoll(t *testing.T) {
	root, control, key, sha, input := scheduledTrial(t)
	resume := func(commit bool) error {
		return resumeManualInstall(root, control, input, sha, keepBootOK, keepBootOK, commit, keepReturnVerifyFixture, sync104)
	}
	manualUCIMust(t, resume(false))
	pollTrialFeed(t, root)
	before, err := trialTree(filepath.Join(root, "etc"), "wellboard")
	manualUCIMust(t, err)
	err = resume(false)
	manualUCINotCreated(t, filepath.Join(key, ManualApproval))
	manualUCINotCreated(t, filepath.Join(control, manualInstalled))
	manualUCIMust(t, manualKeepBootReady(filepath.Join(root, "etc")))
	if errors.Is(err, ErrManualTreeChanged) {
		t.Fatal("first scheduled poll alone caused profile_changed before approval")
	}
	manualUCIMust(t, err)
	manualUCIMust(t, resume(true))
	decision, err := readManualRecord[resumeKeepDecision](key, resumeKeepProduct, ManualApproval)
	manualUCIMust(t, err)
	if decision.HWID == "" || decision.HWID != before["wellboard/hwid"].Digest {
		t.Fatal("decision missing identity pin")
	}
	j, err := readManualJournal(key)
	manualUCIMust(t, err)
	var digest string
	manualUCIMust(t, verifyRunningTrial(root, key, j.Pin, &digest))
	if digest != sha {
		t.Fatal("core drifted")
	}
	after, err := trialTree(filepath.Join(root, "etc"), "wellboard")
	manualUCIMust(t, err)
	if !maps.Equal(before, after) {
		t.Fatal("modified the running tree")
	}
	w, err := beginManualInstalledReturn(root, control, input.ID, keepBootOK, sha, keepReturnVerifyFixture, sync104)
	if err != nil || !w.Armed() {
		t.Fatal("return rejected scheduled identity", err)
	}
	for i := 0; i < 2; i++ {
		manualUCIMust(t, exchangeManualTrial(root, key, j.Pin, false, keepBootOK))
		parked, err := trialTree(filepath.Join(key, "trial-"+j.Pin), "data")
		manualUCIMust(t, err)
		if !maps.Equal(before, parked) {
			t.Fatal("lost manager data on return")
		}
	}
}

func TestTrialHWIDRejectsDrift(t *testing.T) {
	root, _, key, _, _ := scheduledTrial(t)
	pollTrialFeed(t, root)
	j, err := readManualJournal(key)
	manualUCIMust(t, err)
	dir := filepath.Join(root, "etc/wellboard")
	path := filepath.Join(dir, "hwid")
	data, err := os.ReadFile(path)
	manualUCIMust(t, err)
	verify := func() error { return verifyRunningTrial(root, key, j.Pin, nil) }
	manualUCIMust(t, verify())
	for _, mode := range []string{"wrong-device", "salt", "format", "newline", "short", "long", "permissions", "hardlink", "symlink", "pre-journal", "extra-file", "changed-source", "journal-absent"} {
		t.Run(mode, func(t *testing.T) {
			raw := append([]byte(nil), data...)
			t.Cleanup(func() {
				manualUCIMust(t, os.Remove(path))
				manualUCIMust(t, write104(path, data))
				manualUCIMust(t, verify())
			})
			switch mode {
			case "wrong-device":
				m := hwid.Manager{Dir: dir, Prod: true, MAC: "02:00:00:00:00:42"}
				_, err := m.Generate()
				manualUCIMust(t, err)
			case "permissions":
				manualUCIMust(t, os.Chmod(path, 0644))
			case "hardlink":
				other := filepath.Join(root, "duplicate")
				manualUCIMust(t, os.Link(path, other))
				t.Cleanup(func() { manualUCIMust(t, os.Remove(other)) })
			case "symlink":
				other := filepath.Join(root, "other")
				manualUCIMust(t, os.Rename(path, other))
				manualUCIMust(t, os.Symlink(other, path))
			case "pre-journal":
				manualUCIMust(t, os.Chtimes(path, time.Unix(1, 0), time.Unix(1, 0)))
			case "extra-file":
				extra := path + ".bak"
				manualUCIMust(t, write104(extra, data))
				t.Cleanup(func() { manualUCIMust(t, os.Remove(extra)) })
			case "changed-source", "journal-absent":
				file := filepath.Join(dir, "profiles/journal.json")
				if mode == "changed-source" {
					file = filepath.Join(dir, "profiles/subscription-urls", store.Digest([]byte("initial"))+".json")
				}
				saved := filepath.Join(root, "held")
				manualUCIMust(t, os.Rename(file, saved))
				t.Cleanup(func() { manualUCIMust(t, os.Rename(saved, file)) })
				if mode == "changed-source" {
					original, err := os.ReadFile(saved)
					manualUCIMust(t, err)
					manualUCIMust(t, write104(file, append(original, '\n')))
				}
			default:
				switch mode {
				case "salt":
					raw[33] = 'G'
				case "format":
					raw[32] = ' '
				case "newline":
					raw[97] = ' '
				case "short":
					raw = raw[:97]
				case "long":
					raw = append(raw, '\n')
				}
				manualUCIMust(t, os.WriteFile(path, raw, 0600))
			}
			if verify() == nil || exchangeManualTrial(root, key, j.Pin, false, keepBootOK) == nil {
				t.Fatal("accepted foreign change")
			}
		})
	}
}

func TestTrialHWIDRequiresScheduledSource(t *testing.T) {
	root, _, key, _, _ := scheduledTrial(t)
	pollTrialFeed(t, root)
	dir := filepath.Join(root, "etc/wellboard")
	tree, err := trialTree(filepath.Join(root, "etc"), "wellboard")
	manualUCIMust(t, err)
	raw, err := os.ReadFile(filepath.Join(dir, "baseline.json"))
	manualUCIMust(t, err)
	var p model.Profile
	manualUCIMust(t, json.Unmarshal(raw, &p))
	ok := func() bool { return scheduledTrialHWID(root, dir, p, tree["wellboard/hwid"]) }
	if !ok() {
		t.Fatal("valid scheduled source rejected")
	}
	p.Subscriptions[0].Enabled = false
	if ok() {
		t.Fatal("disabled source accepted")
	}
	p.Subscriptions[0].Enabled = true
	p.Subscriptions[0].AutoMinutes = 0
	if ok() {
		t.Fatal("manual source accepted")
	}
	p.Subscriptions[0].AutoMinutes = 60
	p.Subscriptions[0].URLRef = "missing"
	if ok() {
		t.Fatal("unresolved source accepted")
	}
	j, err := readManualJournal(key)
	manualUCIMust(t, err)
	manualUCIMust(t, os.Remove(filepath.Join(root, "sys/class/net/br-lan/address")))
	if verifyRunningTrial(root, key, j.Pin, nil) == nil {
		t.Fatal("accepted missing LAN address")
	}
}

func TestResumeHWIDPin(t *testing.T) {
	root, control, key, sha, input := scheduledTrial(t)
	pollTrialFeed(t, root)
	dir := filepath.Join(root, "etc/wellboard")
	m := hwid.Manager{Dir: dir, Prod: true, MAC: testTrialMAC}
	rotate := func() error { _, err := m.Generate(); return err }
	resume := func(probe func() error) error {
		return resumeManualInstall(root, control, input, sha, keepBootOK, probe, true, keepReturnVerifyFixture, sync104)
	}
	if err := resume(rotate); !errors.Is(err, ErrManualTreeChanged) || errors.Is(err, ErrSnapshotPublished) {
		t.Fatal("undetected replacement during probes", err)
	}
	manualUCINotCreated(t, filepath.Join(key, ManualApproval))
	manualUCIMust(t, manualKeepBootReady(filepath.Join(root, "etc")))
	manualUCIMust(t, resume(keepBootOK))
	original, err := os.ReadFile(m.Path())
	manualUCIMust(t, err)
	startReturn := func() error {
		_, err := beginManualInstalledReturn(root, control, input.ID, keepBootOK, sha, keepReturnVerifyFixture, sync104)
		return err
	}
	manualUCIMust(t, rotate())
	if startReturn() == nil {
		t.Fatal("accepted a new identity for the same LAN after approval")
	}
	manualUCIMust(t, os.Remove(m.Path()))
	if startReturn() == nil {
		t.Fatal("accepted a lost identity after approval")
	}
	manualUCIMust(t, checkManualKeepBoot(filepath.Join(root, "etc"), filepath.Join(key, "keep-boot")))
	manualUCIMust(t, write104(m.Path(), original))
	manualUCIMust(t, startReturn())
	j, err := readManualJournal(key)
	manualUCIMust(t, err)
	manualUCIMust(t, rotate())
	if exchangeManualTrial(root, key, j.Pin, false, keepBootOK) == nil {
		t.Fatal("accepted a new identity after removal of boot links")
	}
}
