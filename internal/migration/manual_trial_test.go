package migration

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestManualTrialExchange(t *testing.T) {
	root := t.TempDir()
	pin := strings.Repeat("a", 64)
	key := filepath.Join(root, "keys")
	source := filepath.Join(root, "candidate-routes")
	live := filepath.Join(root, "etc/wellboard")
	for _, dir := range []string{root, key, live, source, source + "/profiles", source + "/sources", source + "/sources/proxies"} {
		manualUCIMust(t, os.MkdirAll(dir, 0700))
		manualUCIMust(t, os.Chmod(dir, 0700))
	}
	for _, name := range []string{"baseline.json", "network.json", "network-site.json", "routes.json", "profiles/example", "sources/proxies/node"} {
		manualUCIMust(t, write104(filepath.Join(source, name), []byte(name)))
	}
	manualUCIMust(t, write104(key+"/uci.key", []byte(strings.Repeat("d", 64))))
	ok := func() error { return nil }
	swap := func(on bool) error { return exchangeManualTrial(root, key, pin, on, ok) }
	manualUCIMust(t, swap(false))
	if swap(true) == nil {
		t.Fatal("published without stage")
	}
	if stageTrialProfile(source, key, pin, ok) == nil {
		t.Fatal("accepted missing source pins")
	}
	manualUCIMust(t, RecordTrialSources(source, map[string]string{"absent": strings.Repeat("a", 64)}))
	if stageTrialProfile(source, key, pin, ok) == nil {
		t.Fatal("accepted missing source object")
	}
	manualUCIMust(t, os.Remove(filepath.Join(source, trialSources)))
	manualUCIMust(t, RecordTrialSources(source, map[string]string{}))
	manualUCIMust(t, stageTrialProfile(source, key, pin, ok))
	manualUCIMust(t, swap(false))
	manualUCIMust(t, write104(live+"/foreign", []byte("mine")))
	if swap(true) == nil {
		t.Fatal("overwrote foreign data")
	}
	manualUCIMust(t, os.Remove(live+"/foreign"))
	calls := 0
	abort := errors.New("disconnect")
	err := exchangeManualTrial(root, key, pin, true, func() error {
		calls++
		if calls == 3 {
			return abort
		}
		return nil
	})
	if !errors.Is(err, abort) {
		t.Fatal(err)
	}
	manualUCINotCreated(t, live+"/routes.json")
	manualUCIMust(t, swap(false))
	manualUCINotCreated(t, live+"/baseline.json")
	manualUCIMust(t, swap(true))
	slot := key + "/trial-" + pin
	manualUCIMust(t, os.Rename(slot, key+"/away"))
	if swap(false) == nil {
		t.Fatal("accepted missing recovery slot")
	}
	manualUCIMust(t, os.Rename(key+"/away", slot))
	tag, err := os.ReadFile(slot + "/tag")
	manualUCIMust(t, err)
	manualUCIMust(t, os.WriteFile(slot+"/tag", make([]byte, 32), 0600))
	if swap(false) == nil {
		t.Fatal("accepted corrupted trial tag")
	}
	manualUCIMust(t, os.WriteFile(slot+"/tag", tag, 0600))
	manualUCIMust(t, swap(true))
	manualUCIMust(t, swap(true))
	path := live + "/sources/proxies/node"
	manualUCIMust(t, os.WriteFile(path, []byte("edited"), 0600))
	if swap(false) == nil {
		t.Fatal("accepted changed data")
	}
	b, err := os.ReadFile(path)
	if err != nil || string(b) != "edited" {
		t.Fatal("lost edit")
	}
	manualUCIMust(t, os.WriteFile(path, []byte("sources/proxies/node"), 0600))
	manualUCIMust(t, swap(false))
	manualUCIMust(t, swap(false))
	entries, err := os.ReadDir(live)
	if err != nil || len(entries) != 0 {
		t.Fatal("factory not empty")
	}
	b, err = os.ReadFile(key + "/trial-" + pin + "/data/sources/proxies/node")
	if err != nil || string(b) != "sources/proxies/node" {
		t.Fatal("lost staged profile")
	}
}

func TestManualTrialBootstrap(t *testing.T) {
	for _, mode := range []string{"commit", "before-journal", "edited", "corrupt", "wrong-revision", "wrong-source", "extra", "missing-object", "journal-only", "wrong-mode", "missing-pin", "second-revision", "legacy", "other-core", "core-mode"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			pin := strings.Repeat("a", 64)
			key := filepath.Join(root, "keys")
			source := filepath.Join(root, "candidate-routes")
			live := filepath.Join(root, "etc/wellboard")
			for _, dir := range []string{root, key, live, source, source + "/profiles", source + "/sources"} {
				manualUCIMust(t, os.MkdirAll(dir, 0700))
				manualUCIMust(t, os.Chmod(dir, 0700))
			}
			manualUCIMust(t, write104(key+"/uci.key", []byte(strings.Repeat("d", 64))))
			for _, name := range []string{"network.json", "network-site.json"} {
				manualUCIMust(t, write104(source+"/"+name, []byte("{}")))
			}
			profile := model.Profile{ID: "initial", SchemaVersion: 1, Revision: 1, DefaultAction: model.RouteAction{Kind: "DIRECT"}}
			raw, err := json.Marshal(profile)
			manualUCIMust(t, err)
			manualUCIMust(t, write104(source+"/baseline.json", append(raw, '\n')))
			var fields map[string]json.RawMessage
			manualUCIMust(t, json.Unmarshal(raw, &fields))
			object, err := json.Marshal(fields)
			manualUCIMust(t, err)
			content := []byte("fixture")
			digest := store.Digest(content)
			pins := map[string]string{"source": digest}
			manualUCIMust(t, write104(source+"/profiles/"+digest, content))
			manualUCIMust(t, RecordTrialSources(source, pins))
			if mode != "legacy" {
				if RecordTrialCore(source, "invalid") == nil {
					t.Fatal("bad digest accepted")
				}
				manualUCIMust(t, RecordTrialCore(source, strings.Repeat("b", 64)))
			}
			ok := func() error { return nil }
			swap := func(on bool) error { return exchangeManualTrial(root, key, pin, on, ok) }
			manualUCIMust(t, stageTrialProfile(source, key, pin, ok))
			manualUCIMust(t, swap(true))
			var prepared string
			if err := verifyPublishedTrial(root, key, pin, false, &prepared); (err == nil) != (mode != "legacy") || err == nil && prepared != strings.Repeat("b", 64) {
				t.Fatal("wrong pre-start authorization", mode, err)
			}
			vault := store.Vault{Root: live + "/profiles"}
			snap := store.Snapshot{ID: profile.ID, Schema: 1, Revision: 1, At: time.Now().UTC(), Reason: "apply", Initiator: "rpcd", Digest: store.Digest(object), Sources: pins}
			if mode != "journal-only" {
				manualUCIMust(t, vault.Stage(snap, object, nil, nil))
			}
			journal := store.Journal{Result: "COMMITTED", History: []store.Snapshot{snap}}
			switch mode {
			case "wrong-revision":
				journal.History[0].Revision++
			case "wrong-source":
				journal.History[0].Sources = map[string]string{"another": digest}
			case "second-revision":
				journal.History = append(journal.History, snap)
			}
			if mode != "before-journal" {
				manualUCIMust(t, vault.Write(journal))
			}
			switch mode {
			case "edited":
				manualUCIMust(t, os.WriteFile(vault.Root+"/"+snap.Digest, []byte("wrong"), 0600))
			case "corrupt":
				manualUCIMust(t, os.WriteFile(vault.Root+"/journal.json", []byte("{}"), 0600))
			case "extra":
				manualUCIMust(t, write104(live+"/note", []byte("foreign")))
			case "missing-object":
				manualUCIMust(t, os.Remove(vault.Root+"/"+snap.Digest))
			case "wrong-mode":
				manualUCIMust(t, os.Chmod(vault.Root+"/journal.json", 0644))
			case "other-core":
				manualUCIMust(t, os.WriteFile(live+"/"+trialCore, []byte(strings.Repeat("c", 64)), 0600))
			case "core-mode":
				manualUCIMust(t, os.Chmod(live+"/"+trialCore, 0644))
			case "missing-pin":
				manualUCIMust(t, os.Remove(vault.Root+"/"+digest))
			}
			if verifyPublishedTrial(root, key, pin, false, nil) == nil {
				t.Fatal("reused a started trial")
			}
			var sha string
			if err := verifyRunningTrial(root, key, pin, &sha); (err == nil) != (mode == "commit") {
				t.Fatal("wrong running trial authorization", mode, err)
			}
			if mode == "commit" && sha != strings.Repeat("b", 64) {
				t.Fatal("wrong digest")
			}
			before, err := trialTree(root+"/etc", "wellboard")
			manualUCIMust(t, err)
			if swap(true) == nil {
				t.Fatal("accepted modified profile for publication")
			}
			err = swap(false)
			if mode != "commit" && mode != "before-journal" && mode != "legacy" {
				if err == nil {
					t.Fatal("foreign change accepted")
				}
				after, e := trialTree(root+"/etc", "wellboard")
				manualUCIMust(t, e)
				if manualReturnDigest(after) != manualReturnDigest(before) {
					t.Fatal("changed rejected data")
				}
				return
			}
			manualUCIMust(t, err)
			manualUCIMust(t, swap(false))
			if swap(true) == nil {
				t.Fatal("republished bootstrapped data")
			}
			if verifyRunningTrial(root, key, pin, nil) == nil {
				t.Fatal("authorized parked profile")
			}
			after, e := trialTree(key+"/trial-"+pin, "data")
			manualUCIMust(t, e)
			if manualReturnDigest(after) != manualReturnDigest(before) {
				t.Fatal("lost manager data")
			}
		})
	}
}
