package migration

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/wellboard/wellboard/internal/backup"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/nikki"
	"github.com/wellboard/wellboard/internal/store"
	"golang.org/x/sys/unix"
)

func (old Staged) publicSourceLabel(text string) bool {
	if old.Identity.HWID == "" && old.Identity.Salt == "" {
		return !strings.Contains(text, "://")
	}
	return old.public104(text)
}

// Only sources are staged here. Other parts of a legacy state may contain
// null arrays or provider-defined keys that are not valid profile JSON.
func manualSourceState(raw []byte, feeds NikkiSources104) (model.State, error) {
	var state model.State
	if !json.Valid(raw) || !utf8.Valid(raw) {
		return state, ErrSnapshot
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	tok, err := d.Token()
	if err != nil || tok != json.Delim('{') {
		return state, ErrSnapshot
	}
	seen := make(map[string]bool)
	for d.More() {
		token, e := d.Token()
		k, ok := token.(string)
		if e != nil || !ok || seen[k] || strings.ToLower(k) != k {
			return model.State{}, ErrSnapshot
		}
		seen[k] = true
		var part json.RawMessage
		if d.Decode(&part) != nil {
			return model.State{}, ErrSnapshot
		}
		switch k {
		case "version":
			if json.Unmarshal(part, &state.Version) != nil {
				return model.State{}, ErrSnapshot
			}
		case "sources":
			if !bytes.Equal(part, []byte("null")) && !model.StrictJSON(part, &state.Sources) {
				return model.State{}, ErrSnapshot
			}
		}
		clear(part)
	}
	if state.Version != store.CurrentVersion {
		return model.State{}, ErrSnapshot
	}
	var labels []nikki.SubscriptionEntry
	for _, src := range state.Sources {
		if src.Kind != string(model.SourceSubscription) {
			continue
		}
		if !model.ValidSubscriptionURL(src.URL) {
			return model.State{}, ErrSnapshot
		}
		labels = append(labels, nikki.SubscriptionEntry{URL: src.URL, Name: src.Name}, nikki.SubscriptionEntry{URL: src.URL, Name: src.ID})
	}
	for _, u := range feeds.urls {
		label := feeds.names[u]
		if label == "" {
			label = "Nikki"
		}
		labels = append(labels, nikki.SubscriptionEntry{URL: u, Name: label})
	}
	if !nikki.SafeSubscriptionLabels(labels) {
		return model.State{}, ErrSnapshot
	}
	return state, nil
}

func StageManualSources(scratch string) (Inventory104, error) {
	var fs unix.Statfs_t
	if !privateDir(scratch) || filepath.Dir(scratch) != "/tmp" || !strings.HasPrefix(filepath.Base(scratch), "wb-restore-") || unix.Statfs(scratch, &fs) != nil || fs.Type != unix.TMPFS_MAGIC {
		return Inventory104{}, ErrSnapshot
	}
	root := filepath.Join(scratch, "restored")
	feeds, err := readManualSources(context.Background(), root)
	if err != nil {
		return Inventory104{}, err
	}
	return stageManualSources(root, filepath.Join(scratch, "candidate-sources"), feeds)
}

func stageManualSources(root, dest string, feeds NikkiSources104) (Inventory104, error) {
	var empty Inventory104
	data := filepath.Join(root, "wellboard")
	config := filepath.Join(root, "config")
	path := filepath.Join(data, "state.json")
	identity := filepath.Join(data, "hwid")
	if !privateDir(root) || !privateDir(config) || !privateDir(data) || root == "/etc" || filepath.Dir(root) != filepath.Dir(dest) || len(feeds.urls) == 0 || feeds.config.Digest == "" || feeds.loaded != nil || feeds.policy != nil {
		return empty, ErrSnapshot
	}
	unchanged := func() bool {
		current, err := configState104(filepath.Join(config, "nikki"))
		return err == nil && current == feeds.config
	}
	if !unchanged() {
		return empty, ErrNikkiSources104
	}
	raw, err := readLegacy(path, 8<<20, false)
	if err != nil || !utf8.Valid(raw) {
		return empty, ErrSnapshot
	}
	defer clear(raw)
	state, err := manualSourceState(raw, feeds)
	if err != nil {
		return empty, err
	}
	files := map[string][]byte{"state.json": raw}
	if _, err := os.Lstat(identity); err == nil {
		id, err := readLegacy(identity, 256, true)
		if err != nil || len(id) == 0 {
			return empty, ErrSnapshot
		}
		defer clear(id)
		files["hwid"] = id
	} else if !errors.Is(err, os.ErrNotExist) {
		return empty, ErrSnapshot
	}
	return stageFiles104(dest, files, backup.Bundle{}, func(stage string, files map[string][]byte, _ backup.Bundle) (Inventory104, error) {
		var report Inventory104
		var err error
		if id, ok := files["hwid"]; ok {
			report, err = writeProfile104(stage, files, onlySources104, nil, &feeds)
			saved, e := readLegacy(identity, 256, true)
			defer clear(saved)
			if e != nil || !bytes.Equal(saved, id) {
				return empty, ErrManualTreeChanged
			}
		} else {
			old := Staged{State: state}
			report, err = writeStagedProfile(stage, files, onlySources104, nil, &feeds, old)
			if _, e := os.Lstat(identity); !errors.Is(e, os.ErrNotExist) {
				return empty, ErrManualTreeChanged
			}
		}
		if err != nil {
			return empty, err
		}
		saved, e := readLegacy(path, 8<<20, false)
		defer clear(saved)
		if e != nil || !bytes.Equal(saved, raw) || !unchanged() {
			return empty, ErrManualTreeChanged
		}
		return report, nil
	})
}
