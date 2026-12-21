package profilecmd

import (
	"context"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"github.com/wellboard/wellboard/internal/catalog"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/sources"
	"github.com/wellboard/wellboard/internal/store"
)

const listLimit = 1 << 20

func regular(path string) (io.ReadCloser, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > listLimit {
		f.Close()
		return nil, sources.ErrInvalid
	}
	return f, nil
}

// The updater supplies expanded catalog lists named by opaque URLRef, never a URL.
// WB-06 restores by digest, so publish the validated bytes before returning pins.
func (h helper) resolve(p model.Profile) (map[string]string, error) {
	pins := map[string]string{}
	ips, sites := categoryTags(p)
	if err := pinTags(h, pins, ipPin, "GeoIP.dat", ips); err != nil {
		return nil, err
	}
	if err := pinTags(h, pins, sitePin, "GeoSite.dat", sites); err != nil {
		return nil, err
	}
	if len(p.RuleSources) == 0 {
		return pins, nil
	}
	if err := os.MkdirAll(h.vault, 0700); err != nil {
		return nil, err
	}
	loader := sources.Loader{Dir: h.vault, Validate: func(_ context.Context, _, path string) error {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		_, err = catalog.Parse(string(data))
		return err
	}}
	for _, src := range p.RuleSources {
		s := sources.Source{ID: src.ID, Kind: src.Kind, Format: "catalog", MaxDownload: listLimit, MaxExpanded: listLimit, Local: func() (io.ReadCloser, error) { return regular(filepath.Join(h.current, src.URLRef)) }}
		v, err := loader.Stage(context.Background(), s, sources.Version{})
		if err != nil {
			return nil, err
		}
		if err = os.Rename(v.Path, filepath.Join(h.vault, v.SHA256)); err != nil {
			os.Remove(v.Path)
			return nil, err
		}
		pins[src.ID] = v.SHA256
	}
	return pins, nil
}
func (h helper) pinned(pin string) (catalog.List, error) {
	b, err := h.blob(pin)
	if err != nil {
		return catalog.List{}, err
	}
	return catalog.Parse(string(b))
}
func (h helper) blob(pin string) ([]byte, error) {
	if _, err := hex.DecodeString(pin); len(pin) != 64 || err != nil {
		return nil, sources.ErrInvalid
	}
	f, err := regular(filepath.Join(h.vault, pin))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, listLimit+1))
	if err != nil || len(b) > listLimit || store.Digest(b) != pin {
		return nil, sources.ErrInvalid
	}
	return b, nil
}
