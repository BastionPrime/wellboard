package migration

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"

	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/nikki"
	"github.com/wellboard/wellboard/internal/store"
)

type nikkiProvider104 struct {
	Type, Behavior, Format, Path, URL string
	Interval                          int
	Extra                             map[string]any `yaml:",inline"`
}

type nikkiList104 struct {
	name, path, digest, kind string
	url                      string
	interval                 int
	data                     []byte
}

func readNikkiList104(path string) ([]byte, error) {
	return readNikkiListAt(filepath.Dir(nikki.RunConfigPath), filepath.Dir(nikki.RunConfigPath), path)
}

func readNikkiListAt(root, originalRoot, path string) ([]byte, error) {
	rel := strings.TrimPrefix(path, "./")
	if filepath.IsAbs(path) {
		rel = strings.TrimPrefix(path, originalRoot+"/")
	}
	if !filepath.IsLocal(rel) || filepath.Clean(rel) != rel || !bootDir104(root) || len(rel) > 1024 {
		return nil, ErrNikkiRules104
	}
	ext := filepath.Ext(rel)
	if ext != ".yaml" && ext != ".yml" {
		return nil, ErrNikkiRules104
	}
	dir := root
	parts := strings.Split(rel, "/")
	for _, part := range parts[:len(parts)-1] {
		dir = filepath.Join(dir, part)
		if !bootDir104(dir) {
			return nil, ErrNikkiRules104
		}
	}
	return readLegacy(filepath.Join(root, rel), 1<<20, false)
}

type listUse104 struct {
	name      string
	noResolve bool
}

func (p *nikkiPolicy104) captureLists(defs map[string]nikkiProvider104, read func(string) ([]byte, error)) error {
	seen := map[listUse104]bool{}
	remaining := 8 << 20
	for _, row := range p.rows {
		use := listUse104{row.Value, row.NoResolve}
		if row.Type != "RULE-SET" || seen[use] {
			continue
		}
		fail := func(reason string) error { return routeFailure(reason, row.Index, len(p.rows)) }
		def, ok := defs[row.Value]
		if !ok {
			return fail("list_missing")
		}
		if !model.ValidID(row.Value) || len(seen) >= 512 {
			return fail("list_id_or_limit")
		}
		switch def.Format {
		case "", "yaml":
		case "mrs":
			return fail("list_mrs")
		case "text":
			return fail("list_text")
		default:
			return fail("list_format")
		}
		switch def.Type {
		case "file":
			if def.URL != "" {
				return fail("list_file_origin")
			}
		case "http":
			if !model.ValidSubscriptionURL(def.URL) {
				return fail("list_origin")
			}
			if len(def.Extra) != 0 || def.Interval < 0 || def.Interval > 31*86400 || def.Interval > 0 && def.Interval < 60 {
				return fail("list_options")
			}
		default:
			return fail("list_type")
		}
		kind := "domain"
		switch def.Behavior {
		case "domain":
			if row.NoResolve {
				return fail("list_modifier")
			}
		case "ipcidr":
			kind = "ip"
			if row.NoResolve {
				kind = "cidr_no_resolve"
			}
		case "classical":
			return fail("list_classical")
		default:
			return fail("list_behavior")
		}
		raw, err := read(def.Path)
		if err != nil || len(raw) > remaining {
			return fail("list_file_or_size")
		}
		data, err := parseList104(raw, kind)
		if err != nil || len(data) > remaining {
			return fail("list_content_or_size")
		}
		remaining -= max(len(raw), len(data))
		p.lists = append(p.lists, nikkiList104{name: row.Value, kind: kind, path: def.Path, url: def.URL, interval: def.Interval, digest: store.Digest(raw), data: data})
		seen[use] = true
	}
	return nil
}

func (p *nikkiPolicy104) stageLists(stage string, profile *model.Profile) (map[listUse104]string, error) {
	ids := map[listUse104]string{}
	if len(p.lists) == 0 {
		return ids, nil
	}
	dir := filepath.Join(stage, "sources")
	if os.MkdirAll(dir, 0700) != nil || !privateDir(dir) {
		return nil, ErrNikkiRules104
	}
	for _, list := range p.lists {
		use := listUse104{list.name, list.kind == "cidr_no_resolve"}
		key, name := list.name, list.name
		if use.noResolve {
			key += "\x00no-resolve"
			name += " (no-resolve)"
		}
		id := "list_" + store.Digest([]byte(key))[:24]
		ref := model.NewID()
		if list.url != "" {
			ref = "rs_" + ref
			v := store.Vault{Root: filepath.Join(stage, "profiles")}
			if v.SaveRuleOrigin(store.RuleOrigin{Profile: profile.ID, Source: id, Kind: list.kind, Ref: ref, URL: list.url, Interval: list.interval}) != nil {
				return nil, ErrNikkiRules104
			}
		}
		path := filepath.Join(dir, ref)
		if write104(path, list.data) != nil {
			return nil, ErrNikkiRules104
		}
		saved, err := readLegacy(path, 1<<20, true)
		if err != nil || !bytes.Equal(saved, list.data) {
			return nil, ErrNikkiRules104
		}
		ids[use] = id
		profile.RuleSources = append(profile.RuleSources, model.RuleSource{ID: id, Name: name, Kind: list.kind, URLRef: ref})
	}
	if sync104(dir) != nil {
		return nil, ErrNikkiRules104
	}
	return ids, nil
}
