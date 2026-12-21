package sources

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/wellboard/wellboard/internal/catalog"
	"github.com/wellboard/wellboard/internal/model"
)

const ruleSetLimit = 1 << 20

type RuleSetVersion struct {
	Version
	Origin string `json:"-"`
}

func readRuleSet(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, ErrInvalid
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Size() < 1 || st.Size() > ruleSetLimit || st.Sys().(*syscall.Stat_t).Nlink != 1 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return nil, ErrInvalid
	}
	raw, err := io.ReadAll(io.LimitReader(f, ruleSetLimit+1))
	if err != nil || int64(len(raw)) != st.Size() {
		return nil, ErrInvalid
	}
	return raw, nil
}

// Keep validators bound to the exact remote resource. The on-disk candidate
// contains the provider bytes; only the normalized catalog is passed to the core.
func (l Loader) StageRuleSet(ctx context.Context, s Source, old RuleSetVersion) (RuleSetVersion, []byte, error) {
	if s.Local != nil || s.Format != "yaml" || !model.ValidSubscriptionURL(s.URL) || !model.ValidID(s.ID) || (s.Kind != "domain" && s.Kind != "ip" && s.Kind != "cidr_no_resolve") {
		return old, nil, ErrInvalid
	}
	if s.MaxDownload <= 0 || s.MaxDownload > ruleSetLimit || s.MaxExpanded <= 0 || s.MaxExpanded > ruleSetLimit {
		return old, nil, ErrSize
	}
	dir, err := filepath.EvalSymlinks(l.Dir)
	if err != nil || dir != l.Dir || !filepath.IsAbs(dir) {
		return old, nil, ErrInvalid
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return old, nil, ErrInvalid
	}
	origin := fmt.Sprintf("%x", sha256.Sum256([]byte(s.ID+"\x00"+s.Kind+"\x00"+s.URL)))
	var cache Version
	if old.Origin == origin && filepath.Dir(old.Path) == dir && filepath.Clean(old.Path) == old.Path {
		if st, e := os.Lstat(old.Path); e == nil && st.Mode().IsRegular() {
			cache = old.Version
		}
	}
	var normalized []byte
	var digest string
	validate := l.Validate
	l.Validate = func(ctx context.Context, format, path string) error {
		raw, e := readRuleSet(path)
		if e != nil {
			return e
		}
		data, e := catalog.NormalizeRuleSet(raw, s.Kind)
		if e != nil || int64(len(data)) > s.MaxExpanded {
			return ErrInvalid
		}
		if validate != nil && validate(ctx, format, path) != nil {
			return ErrInvalid
		}
		digest = fmt.Sprintf("%x", sha256.Sum256(raw))
		normalized = data
		return nil
	}
	v, err := l.Stage(ctx, s, cache)
	if err != nil {
		return old, nil, err
	}
	if digest != v.SHA256 || len(normalized) == 0 {
		if v.Path != old.Path {
			os.Remove(v.Path)
		}
		return old, nil, ErrInvalid
	}
	return RuleSetVersion{Version: v, Origin: origin}, normalized, nil
}

func (l Loader) RetireRuleSetCache(v RuleSetVersion) error {
	if v.Path == "" {
		return nil
	}
	dir, err := filepath.EvalSymlinks(l.Dir)
	if err != nil || !filepath.IsAbs(dir) || dir != l.Dir || filepath.Dir(v.Path) != dir || filepath.Clean(v.Path) != v.Path || !strings.HasPrefix(filepath.Base(v.Path), "candidate-") {
		return ErrInvalid
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return ErrInvalid
	}
	before, err := os.Lstat(v.Path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil || !before.Mode().IsRegular() || before.Size() != v.Size {
		return ErrInvalid
	}
	raw, err := readRuleSet(v.Path)
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(raw)) != v.SHA256 {
		return ErrInvalid
	}
	after, err := os.Lstat(v.Path)
	if err != nil || !os.SameFile(before, after) {
		return ErrInvalid
	}
	return os.Remove(v.Path)
}
