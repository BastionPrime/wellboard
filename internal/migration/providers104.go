package migration

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"

	"github.com/wellboard/wellboard/internal/catalog"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
	"github.com/wellboard/wellboard/internal/templates"
	shipped "github.com/wellboard/wellboard/templates"
)

func parseProvider104(raw []byte) ([]byte, error) {
	return parseList104(raw, "domain")
}

func parseList104(raw []byte, kind string) ([]byte, error) {
	data, err := catalog.NormalizeRuleSet(raw, kind)
	if err != nil {
		return nil, ErrSnapshot
	}
	return data, nil
}

func stageProviders104(old Staged, stage string, files map[string][]byte, p *model.Profile) (map[string]string, error) {
	ids := map[string]string{}
	dir := filepath.Join(stage, "sources")
	remaining := 8 << 20
	for _, r := range old.State.Routes {
		for _, name := range r.Providers {
			if !templates.ValidID(strings.ToLower(name)) || !old.public104(name) {
				return nil, ErrSnapshot
			}
			if ids[name] != "" {
				continue
			}
			raw, custom := files["templates/providers/"+name+".yaml"]
			builtin, err := shipped.Provider104(name)
			if !custom {
				if err != nil {
					return nil, ErrSnapshot
				}
				raw = builtin
			} else if err == nil && !bytes.Equal(raw, builtin) {
				// The legacy API referenced shipped lists; a different overlay with
				// the same name is ambiguous, not evidence that it was active.
				return nil, ErrSnapshot
			}
			data, err := parseProvider104(raw)
			if err != nil || len(data) > remaining {
				return nil, ErrSnapshot
			}
			remaining -= len(data)
			if len(ids) == 0 && os.MkdirAll(dir, 0700) != nil {
				return nil, ErrSnapshot
			}
			ref := model.NewID()
			path := filepath.Join(dir, ref)
			if write104(path, data) != nil {
				return nil, ErrSnapshot
			}
			saved, err := readLegacy(path, 1<<20, true)
			if err != nil || !bytes.Equal(saved, data) {
				return nil, ErrSnapshot
			}
			id := "list_" + store.Digest([]byte(name))[:24]
			ids[name] = id
			p.RuleSources = append(p.RuleSources, model.RuleSource{ID: id, Name: name, Kind: "domain", URLRef: ref})
		}
	}
	if len(ids) > 0 && sync104(dir) != nil {
		return nil, ErrSnapshot
	}
	return ids, nil
}
