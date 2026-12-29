package migration

import (
	"maps"
	"path/filepath"

	"github.com/wellboard/wellboard/internal/store"
)

// A tmpfs write can preserve both the inode and ctime, even for different bytes.
type manualSourcePins struct {
	etc    string
	files  refreshPins
	tree   manualTree
	uci    [5]manualUCIStamp
	config string
}

func manualConfigDigest(dir string) (string, error) {
	b, err := collectManualUCI(dir)
	if err != nil {
		return "", ErrManualUCIChanged
	}
	defer clearBundle104(b)
	return store.Digest(b.Entities), nil
}

func (p *manualSourcePins) pinSources(etc string, tree manualTree, stamps [5]manualUCIStamp) error {
	if p.etc != "" || len(tree) == 0 {
		return ErrSnapshot
	}
	config, err := manualConfigDigest(filepath.Join(etc, "config"))
	if err != nil {
		return err
	}
	files := refreshPins{}
	for name := range tree {
		if files.add(filepath.Join(etc, name)) != nil {
			return ErrManualTreeChanged
		}
	}
	*p = manualSourcePins{etc: etc, files: files, tree: maps.Clone(tree), uci: stamps, config: config}
	return nil
}

func (p *manualSourcePins) checkSources() error {
	if p.etc == "" || len(p.tree) == 0 || !p.files.valid() {
		return ErrManualTreeChanged
	}
	tree, err := scanManualTree(p.etc)
	if err != nil || !maps.Equal(tree, p.tree) {
		return ErrManualTreeChanged
	}
	dir := filepath.Join(p.etc, "config")
	if digest, err := manualConfigDigest(dir); err != nil || digest != p.config {
		return ErrManualUCIChanged
	}
	if now, err := manualUCIStamps(dir); err != nil || now != p.uci {
		return ErrManualUCIChanged
	}
	if !p.files.valid() {
		return ErrManualTreeChanged
	}
	return nil
}
