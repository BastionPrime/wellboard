package store

import (
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/wellboard/wellboard/internal/model"
)

const urlIndexLimit = 4 << 20

var ErrSubscriptionURL = errors.New("subscription URL unavailable")
var ErrURLConflict = errors.New("subscription index changed")

// Like Vault, this has a single manager process. Serialize compare-and-replace
// across Vault copies without holding a lock for the lifetime of a draft.
var urlMu sync.Mutex

type urlIndex struct {
	Profile string            `json:"profile"`
	Entries map[string]string `json:"entries"`
}

// URLDraft is private to the draft owner. Copies share cancellation state.
type URLDraft struct{ state *urlState }
type urlState struct {
	vault   Vault
	index   urlIndex
	base    string
	reverse map[string]string
	added   map[string]bool
}

func (URLDraft) String() string     { return "[private subscription draft]" }
func (d URLDraft) GoString() string { return d.String() }

func validSubscriptionURL(raw string) bool {
	if len(raw) > 8192 || !utf8.ValidString(raw) || strings.ContainsAny(raw, " \t\r\n") {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" && u.User == nil
}

func (v Vault) urlDir() string      { return filepath.Join(v.Root, "subscription-urls") }
func urlFile(profile string) string { return Digest([]byte(profile)) + ".json" }

func validURLRef(ref string) bool {
	return len(ref) == 32 && strings.Trim(ref, "0123456789abcdef") == ""
}

func (v Vault) loadURLs(profile string) (*urlState, error) {
	if !model.ValidID(profile) || profile == "." || profile == ".." || !filepath.IsAbs(v.Root) || filepath.Clean(v.Root) != v.Root {
		return nil, ErrSubscriptionURL
	}
	s := &urlState{vault: v, index: urlIndex{profile, make(map[string]string)}, reverse: make(map[string]string)}
	for _, dir := range []string{v.Root, v.urlDir()} {
		info, err := os.Lstat(dir)
		if os.IsNotExist(err) {
			return s, nil
		}
		resolved, e := filepath.EvalSymlinks(dir)
		if err != nil || e != nil || resolved != dir || !info.IsDir() || info.Mode().Perm() != dirMode {
			return nil, ErrSubscriptionURL
		}
	}
	path := filepath.Join(v.urlDir(), urlFile(profile))
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return s, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != fileMode || info.Size() > urlIndexLimit {
		return nil, ErrSubscriptionURL
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, ErrSubscriptionURL
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(info, actual) {
		return nil, ErrSubscriptionURL
	}
	b, err := io.ReadAll(io.LimitReader(f, urlIndexLimit+1))
	var idx urlIndex
	if err != nil || len(b) > urlIndexLimit || !model.StrictJSON(b, &idx) || idx.Profile != profile || idx.Entries == nil {
		return nil, ErrSubscriptionURL
	}
	for ref, raw := range idx.Entries {
		if !validURLRef(ref) || !validSubscriptionURL(raw) || s.reverse[raw] != "" {
			return nil, ErrSubscriptionURL
		}
		s.reverse[raw] = ref
	}
	s.index = idx
	s.base = Digest(b)
	return s, nil
}

// BeginURLs does not create files. The profile ID must come from the trusted active profile.
func (v Vault) BeginURLs(profile string) (*URLDraft, error) {
	urlMu.Lock()
	defer urlMu.Unlock()
	s, err := v.loadURLs(profile)
	if err != nil {
		return nil, err
	}
	return &URLDraft{s}, nil
}

// Put returns an opaque model.Subscription.URLRef, never a URL digest.
func (d URLDraft) Put(raw string) (string, error) {
	urlMu.Lock()
	defer urlMu.Unlock()
	s := d.state
	if s == nil || s.reverse == nil || !validSubscriptionURL(raw) {
		return "", ErrSubscriptionURL
	}
	if ref := s.reverse[raw]; ref != "" {
		return ref, nil
	}
	ref := model.NewID()
	if s.index.Entries[ref] != "" {
		return "", ErrSubscriptionURL
	}
	s.index.Entries[ref] = raw
	s.reverse[raw] = ref
	if s.added == nil {
		s.added = make(map[string]bool)
	}
	s.added[ref] = true
	return ref, nil
}

func (d URLDraft) Has(profile, ref string) bool {
	urlMu.Lock()
	defer urlMu.Unlock()
	return d.state != nil && d.state.index.Profile == profile && d.state.index.Entries[ref] != ""
}

// Fork isolates a batch until every candidate and the resulting profile validate.
func (d URLDraft) Fork() (*URLDraft, error) {
	urlMu.Lock()
	defer urlMu.Unlock()
	if d.state == nil || d.state.reverse == nil {
		return nil, ErrSubscriptionURL
	}
	s := *d.state
	s.reverse = maps.Clone(s.reverse)
	s.added = maps.Clone(s.added)
	s.index.Entries = maps.Clone(s.index.Entries)
	return &URLDraft{&s}, nil
}

// Retain only prunes entries staged by this draft, never the committed index.
func (d URLDraft) Retain(subs []model.Subscription) {
	urlMu.Lock()
	defer urlMu.Unlock()
	if d.state == nil {
		return
	}
	keep := make(map[string]bool, len(subs))
	for _, sub := range subs {
		keep[sub.URLRef] = true
	}
	s := d.state
	for ref := range s.added {
		if !keep[ref] {
			delete(s.reverse, s.index.Entries[ref])
			delete(s.index.Entries, ref)
			delete(s.added, ref)
		}
	}
}

// Cancel drops only the in-memory changes. It never removes committed objects.
func (d URLDraft) Cancel() {
	urlMu.Lock()
	defer urlMu.Unlock()
	if d.state != nil {
		*d.state = urlState{}
	}
}

func (d URLDraft) Commit() error {
	urlMu.Lock()
	defer urlMu.Unlock()
	s := d.state
	if s == nil || s.reverse == nil {
		return ErrSubscriptionURL
	}
	v := s.vault
	current, err := v.loadURLs(s.index.Profile)
	if err != nil {
		return err
	}
	if current.base != s.base {
		return ErrURLConflict
	}
	if len(s.added) > 0 {
		b, err := json.Marshal(s.index)
		if err != nil || len(b) > urlIndexLimit {
			return ErrSubscriptionURL
		}
		parentPath := filepath.Dir(v.Root)
		resolved, err := filepath.EvalSymlinks(parentPath)
		if err != nil || resolved != parentPath {
			return ErrSubscriptionURL
		}
		if os.MkdirAll(v.urlDir(), dirMode) != nil {
			return ErrSubscriptionURL
		}
		parent, err := os.Open(v.Root)
		if err != nil {
			return ErrSubscriptionURL
		}
		defer parent.Close()
		if parent.Sync() != nil || durable(v.urlDir(), urlFile(s.index.Profile), b) != nil {
			return ErrSubscriptionURL
		}
	}
	*s = urlState{}
	return nil
}

// CopySubscriptionURLsTo preserves opaque references only within the same
// profile, in a new vault. The caller cannot supply replacement URLs.
func (v Vault) CopySubscriptionURLsTo(dest Vault, profile string, subs []model.Subscription) error {
	if len(subs) == 0 {
		return ErrSubscriptionURL
	}
	draft, err := dest.BeginURLs(profile)
	if err != nil {
		return err
	}
	defer draft.Cancel()
	if draft.state.base != "" {
		return ErrURLConflict
	}
	urlMu.Lock()
	source, err := v.loadURLs(profile)
	urlMu.Unlock()
	if err != nil {
		return err
	}
	d := draft.state
	d.added = make(map[string]bool, len(subs))
	for _, sub := range subs {
		ref := sub.URLRef
		value, ok := source.index.Entries[ref]
		if !ok || d.added[ref] {
			return ErrSubscriptionURL
		}
		d.index.Entries[ref] = value
		d.reverse[value] = ref
		d.added[ref] = true
	}
	return draft.Commit()
}

// WithURL is for trusted local consumers only. Do not propagate callback errors
// because transport errors can include the complete request URL.
func (v Vault) WithURL(profile, ref string, use func(string) error) error {
	if use == nil || !validURLRef(ref) {
		return ErrSubscriptionURL
	}
	urlMu.Lock()
	s, err := v.loadURLs(profile)
	urlMu.Unlock()
	if err != nil || s.index.Entries[ref] == "" || use(s.index.Entries[ref]) != nil {
		return ErrSubscriptionURL
	}
	return nil
}

func (v Vault) retireURLs(profile string, retired map[string]bool) error {
	if len(retired) == 0 {
		return nil
	}
	urlMu.Lock()
	defer urlMu.Unlock()
	state, err := v.loadURLs(profile)
	if err != nil {
		return err
	}
	before := len(state.index.Entries)
	for ref := range retired {
		delete(state.index.Entries, ref)
	}
	if len(state.index.Entries) == before {
		return nil
	}
	b, err := json.Marshal(state.index)
	if err != nil || len(b) > urlIndexLimit || durable(v.urlDir(), urlFile(profile), b) != nil {
		return ErrSubscriptionURL
	}
	return nil
}
