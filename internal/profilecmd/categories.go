package profilecmd

import (
	"encoding/hex"
	"github.com/wellboard/wellboard/internal/store"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/wellboard/wellboard/internal/geodata"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/routing"
)

func readCategoryFile(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() < 1 || st.Size() > 128<<20 {
		return nil, model.ErrProfile
	}
	data := make([]byte, st.Size())
	if _, err = io.ReadFull(f, data); err != nil {
		return nil, err
	}
	if _, err = f.Read(make([]byte, 1)); err != io.EOF {
		return nil, model.ErrProfile
	}
	return data, nil
}

const ipPin = "@geoip"
const sitePin = "@geosite"

func categoryTags(p model.Profile) (map[string]func(netip.Addr) bool, map[string]func(string) bool) {
	ips := map[string]func(netip.Addr) bool{}
	sites := map[string]func(string) bool{}
	var visit func(*model.Condition)
	visit = func(c *model.Condition) {
		if c == nil {
			return
		}
		switch c.Op {
		case "geoip", "geoip_no_resolve":
			ips[strings.ToLower(c.Value)] = nil
		case "geosite":
			sites[strings.ToLower(c.Value)] = nil
		}
		for i := range c.Children {
			visit(&c.Children[i])
		}
	}
	for _, r := range p.Rules {
		if r.Enabled {
			visit(r.Condition)
		}
	}
	return ips, sites
}

func selectTags[T any](path string, tags map[string]T) ([]byte, error) {
	names := make([]string, 0, len(tags))
	for tag := range tags {
		names = append(names, tag)
	}
	data, err := readCategoryFile(path)
	if err != nil {
		return nil, err
	}
	return geodata.Snapshot(data, names)
}

func pinTags[T any](h helper, pins map[string]string, key, name string, tags map[string]T) error {
	if len(tags) == 0 {
		return nil
	}
	snapshot, err := selectTags(filepath.Join(h.current, name), tags)
	if err != nil {
		return err
	}
	digest, err := (store.Vault{Root: h.vault}).PinSource(snapshot)
	if err != nil {
		return err
	}
	pins[key] = digest
	return nil
}

func (h helper) pinnedCategory(key string) ([]byte, error) {
	if len(key) != 64 {
		return nil, model.ErrProfile
	}
	if _, err := hex.DecodeString(key); err != nil {
		return nil, model.ErrProfile
	}
	data, err := readCategoryFile(filepath.Join(h.vault, key))
	if err != nil {
		return nil, err
	}
	if store.Digest(data) != key {
		return nil, model.ErrProfile
	}
	return data, nil
}

func (h helper) categories(p model.Profile, pins map[string]string, s *routing.Sources) error {
	ips, sites := categoryTags(p)
	_, hasIP := pins[ipPin]
	_, hasSite := pins[sitePin]
	if hasIP != (len(ips) > 0) || hasSite != (len(sites) > 0) {
		return model.ErrProfile
	}
	if len(ips) > 0 {
		data, err := h.pinnedCategory(pins[ipPin])
		if err != nil {
			return err
		}
		for tag := range ips {
			m, err := geodata.IPMatcher(data, tag)
			if err != nil {
				return err
			}
			ips[tag] = m.Match
		}
	}
	if len(sites) > 0 {
		data, err := h.pinnedCategory(pins[sitePin])
		if err != nil {
			return err
		}
		for tag := range sites {
			m, err := geodata.SiteMatcher(data, tag)
			if err != nil {
				return err
			}
			sites[tag] = m.ApplyDomain
		}
	}
	s.IPCategories, s.SiteCategories = ips, sites
	return nil
}
