package migration

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"time"

	"github.com/wellboard/wellboard/internal/backup"
	"github.com/wellboard/wellboard/internal/hwid"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
	"github.com/wellboard/wellboard/internal/subscription"
)

// StageSources104 writes a candidate only, never a bootable baseline or journal.
func StageSources104(archive, dest string, password []byte) (Inventory104, error) {
	return stage104(archive, dest, password, prepareSources104)
}

func prepareSources104(stage string, files map[string][]byte, _ backup.Bundle) (Inventory104, error) {
	return prepareProfile104(stage, files, onlySources104)
}

type scope104 uint8

const (
	onlySources104 scope104 = iota
	withInventory104
	withRoutes104
)

func prepareProfile104(stage string, files map[string][]byte, scope scope104) (Inventory104, error) {
	return writeProfile104(stage, files, scope, nil, nil)
}

func writeProfile104(stage string, files map[string][]byte, scope scope104, prepare func(string, model.Profile) error, feeds *NikkiSources104) (Inventory104, error) {
	var empty Inventory104
	old, err := Import104(files["state.json"], files["hwid"], nil)
	if err != nil {
		return empty, ErrSnapshot
	}
	return writeStagedProfile(stage, files, scope, prepare, feeds, old)
}

func writeStagedProfile(stage string, files map[string][]byte, scope scope104, prepare func(string, model.Profile) error, feeds *NikkiSources104, old Staged) (Inventory104, error) {
	var empty Inventory104
	var err error
	if len(files["hwid"]) == 0 && (scope != onlySources104 || prepare != nil || feeds == nil || feeds.loaded != nil || feeds.policy != nil) {
		return empty, ErrSnapshot
	}
	existing := len(old.State.Sources)
	if feeds != nil && feeds.merge(&old) != nil {
		return empty, ErrNikkiSources104
	}
	profile := model.Profile{ID: "initial", SchemaVersion: model.ProfileSchema, Revision: 1, DefaultAction: model.RouteAction{Kind: "BLOCK"}}
	vault := store.Vault{Root: filepath.Join(stage, "profiles")}
	draft, err := vault.BeginURLs(profile.ID)
	if err != nil {
		return empty, ErrSnapshot
	}
	defer draft.Cancel()
	urls := make(map[string]string)
	now := time.Now().Unix()
	for i, src := range old.State.Sources {
		if src.Kind == string(model.SourceManual) && src.URL == "" {
			continue
		}
		if src.Kind != string(model.SourceSubscription) || !model.ValidSubscriptionURL(src.URL) || !old.publicSourceLabel(src.Name) || !old.publicSourceLabel(src.ID) {
			return empty, ErrSnapshot
		}
		seconds := src.UpdateIntervalSec
		if seconds == 0 {
			seconds = subscription.DefaultIntervalSec
		}
		if seconds < 60 || seconds > 7*24*3600 || seconds%60 != 0 {
			return empty, ErrSnapshot
		}
		ref, err := draft.Put(src.URL)
		if err != nil || urls[ref] != "" {
			return empty, ErrSnapshot
		}
		urls[ref] = src.URL
		sub := model.Subscription{ID: src.ID, Name: src.Name, URLRef: ref, Enabled: src.Enabled && !src.Disabled, AutoMinutes: uint16(seconds / 60)}
		// Nikki prefer controls startup selection, not periodic refresh.
		if i >= existing && feeds != nil && feeds.loaded == nil && feeds.preferences[src.URL] != "" {
			sub.AutoMinutes = 0
		}
		if src.UserInfo != nil {
			sub.ExpiresAt = src.UserInfo.Expire
			if sub.ExpiresAt > 0 && sub.ExpiresAt <= now {
				sub.Unavailable = "expired"
			}
		}
		profile.Subscriptions = append(profile.Subscriptions, sub)
	}
	name := "sources.json"
	if scope >= withInventory104 {
		if addInventory104(old, &profile, vault) != nil {
			return empty, ErrSnapshot
		}
		name = "inventory.json"
	}
	if scope == withRoutes104 && feeds != nil && feeds.policy != nil {
		raw, e := json.Marshal(profile)
		if e != nil || !model.StrictJSON(raw, &profile) {
			return empty, ErrNikkiRules104
		}
		profile, err = feeds.policy.apply(old, profile, stage)
		if err != nil {
			return empty, err
		}
		name = "routes.json"
	} else if scope == withRoutes104 {
		providers, err := stageProviders104(old, stage, files, &profile)
		if err != nil || addRoutes104(old, &profile, providers) != nil {
			return empty, ErrSnapshot
		}
		name = "routes.json"
	} else if len(profile.Subscriptions)+len(profile.Servers) == 0 {
		return empty, ErrSnapshot
	}
	raw, err := json.Marshal(profile)
	var checked model.Profile
	if err != nil || len(raw) > 524288 || !model.StrictJSON(raw, &checked) || checked.Validate() != nil {
		return empty, ErrSnapshot
	}
	if draft.Commit() != nil {
		return empty, ErrSnapshot
	}
	if len(files["hwid"]) != 0 {
		identity := hwid.NewManager(stage, true)
		if write104(identity.Path(), files["hwid"]) != nil {
			return empty, ErrSnapshot
		}
		recorded, err := readLegacy(identity.Path(), 256, true)
		if err != nil || !bytes.Equal(recorded, files["hwid"]) {
			return empty, ErrSnapshot
		}
	}
	for _, sub := range checked.Subscriptions {
		err := vault.WithURL(checked.ID, sub.URLRef, func(value string) error {
			if value != urls[sub.URLRef] {
				return ErrSnapshot
			}
			return nil
		})
		if err != nil {
			return empty, ErrSnapshot
		}
	}
	if prepare != nil {
		if !checked.Standalone() || prepare(stage, checked) != nil {
			return empty, ErrSnapshot
		}
	} else {
		path := filepath.Join(stage, name)
		if write104(path, raw) != nil {
			return empty, ErrSnapshot
		}
		saved, err := readLegacy(path, 524288, true)
		if err != nil || !bytes.Equal(raw, saved) {
			return empty, ErrSnapshot
		}
	}
	report := Inventory104{Subscriptions: len(checked.Subscriptions), Servers: len(checked.Servers), Groups: len(checked.ServerGroups), Routes: len(checked.Rules)}
	for _, g := range checked.ServerGroups {
		if g.Strategy != string(model.GroupFallback) {
			report.GroupsForReview++
		}
	}
	return report, nil
}
