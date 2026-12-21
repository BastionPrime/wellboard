package store

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"github.com/wellboard/wellboard/internal/model"
)

var ErrRuleOrigin = errors.New("invalid rule source binding")

type RuleOrigin struct {
	Profile  string `json:"profile"`
	Source   string `json:"source"`
	Kind     string `json:"kind"`
	Ref      string `json:"ref"`
	URL      string `json:"url"`
	Interval int    `json:"interval"`
}

func (RuleOrigin) String() string     { return "[private rule source]" }
func (r RuleOrigin) GoString() string { return r.String() }
func (r RuleOrigin) valid() bool {
	return model.ValidID(r.Profile) && model.ValidID(r.Source) && ruleRef(r.Ref) && (r.Kind == "domain" || r.Kind == "ip" || r.Kind == "cidr_no_resolve") && model.ValidSubscriptionURL(r.URL) && (r.Interval == 0 || r.Interval >= 60 && r.Interval <= 31*86400)
}
func (v Vault) originDir() string { return filepath.Join(v.Root, "rule-origins") }
func (v Vault) SaveRuleOrigin(r RuleOrigin) error {
	if !r.valid() || !filepath.IsAbs(v.Root) || filepath.Clean(v.Root) != v.Root {
		return ErrRuleOrigin
	}
	dir := v.originDir()
	if privateTree(v.Root, filepath.Dir(v.Root)) != nil {
		return ErrRuleOrigin
	}
	if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
		return ErrRuleOrigin
	}
	if privateTree(dir, filepath.Dir(v.Root)) != nil {
		return ErrRuleOrigin
	}
	if _, err := os.Lstat(filepath.Join(dir, r.Ref)); !errors.Is(err, os.ErrNotExist) {
		return ErrRuleOrigin
	}
	b, err := json.Marshal(r)
	if err != nil || len(b) > 64<<10 || durable(dir, r.Ref, b) != nil {
		return ErrRuleOrigin
	}
	return nil
}
func (v Vault) RuleOrigin(profile string, s model.RuleSource) (RuleOrigin, error) {
	if !ruleRef(s.URLRef) {
		return RuleOrigin{}, os.ErrNotExist
	}
	r, _, err := v.readRuleOrigin(s.URLRef)
	if err != nil {
		return RuleOrigin{}, err
	}
	if r.Profile != profile || r.Source != s.ID || r.Kind != s.Kind {
		return RuleOrigin{}, ErrRuleOrigin
	}
	return r, nil
}

func (v Vault) checkRuleOriginDir() error {
	if !filepath.IsAbs(v.Root) || filepath.Clean(v.Root) != v.Root {
		return ErrRuleOrigin
	}
	root := filepath.Dir(v.Root)
	// Check the parent first: ENOENT below a symlink is not a clean miss.
	for _, dir := range []string{v.Root, v.originDir()} {
		if err := privateTree(dir, root); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return os.ErrNotExist
			}
			return ErrRuleOrigin
		}
	}
	return nil
}

func (v Vault) readRuleOrigin(ref string) (RuleOrigin, os.FileInfo, error) {
	if err := v.checkRuleOriginDir(); err != nil {
		return RuleOrigin{}, nil, err
	}
	return readRuleOriginFile(v.originDir(), ref)
}

func readRuleOriginFile(dir, ref string) (RuleOrigin, os.FileInfo, error) {
	var empty RuleOrigin
	f, err := os.OpenFile(filepath.Join(dir, ref), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if os.IsNotExist(err) {
		return empty, nil, os.ErrNotExist
	}
	if err != nil {
		return empty, nil, ErrRuleOrigin
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != fileMode || st.Size() > 64<<10 || st.Sys().(*syscall.Stat_t).Nlink != 1 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return empty, nil, ErrRuleOrigin
	}
	b, err := io.ReadAll(io.LimitReader(f, 64<<10+1))
	var r RuleOrigin
	if err != nil || int64(len(b)) != st.Size() || !model.StrictJSON(b, &r) || !r.valid() || r.Ref != ref {
		return empty, nil, ErrRuleOrigin
	}
	return r, st, nil
}

func (v Vault) dropRuleOrigin(ref string) error {
	if err := v.checkRuleOriginDir(); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	dir := v.originDir()
	_, st, err := readRuleOriginFile(dir, ref)
	if errors.Is(err, os.ErrNotExist) {
		return syncRuleDir(dir, ErrRuleOrigin)
	}
	if err != nil {
		return err
	}
	return unlinkRuleFile(dir, ref, st, ErrRuleOrigin)
}
