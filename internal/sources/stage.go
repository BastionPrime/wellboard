// Package sources stages private candidate files. Publication belongs to safe apply.
package sources

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

type Source struct {
	ID, Name, Kind, Format   string
	URL                      string                        `json:"-"`
	Local                    func() (io.ReadCloser, error) `json:"-"`
	Gzip                     bool
	MaxDownload, MaxExpanded int64
	SHA256                   string
}
type Version struct {
	Path               string `json:"-"`
	ETag, LastModified string `json:"-"`
	Size               int64
	SHA256             string
	Checked            time.Time
}
type Loader struct {
	Dir       string
	Transport http.RoundTripper
	Validate  func(ctx context.Context, format, path string) error
}

var ErrInvalid = errors.New("invalid source or integrity check failed")
var ErrDownload = errors.New("source unavailable")
var ErrSize = errors.New("source exceeds size limit")
var slot = make(chan struct{}, 1)

// Stage returns the old version on failure. SHA256 covers the expanded data.
// Local is supplied by the trusted storage layer, not a path from the browser.
func (l Loader) Stage(ctx context.Context, s Source, old Version) (Version, error) {
	select {
	case slot <- struct{}{}:
		defer func() { <-slot }()
	case <-ctx.Done():
		return old, ctx.Err()
	}
	if s.MaxDownload <= 0 || s.MaxExpanded <= 0 || l.Validate == nil || s.Format == "" || (s.Local == nil) == (s.URL == "") {
		return old, ErrInvalid
	}
	var input io.ReadCloser
	var v Version
	if s.Local != nil {
		r, e := s.Local()
		if e != nil {
			return old, ErrDownload
		}
		input = r
	} else {
		req, e := http.NewRequestWithContext(ctx, "GET", s.URL, nil)
		if e != nil || req.URL.Scheme != "https" || req.URL.Host == "" || req.URL.User != nil {
			return old, ErrInvalid
		}
		req.Header.Set("Accept-Encoding", "identity")
		conditional := false
		if fi, e := os.Stat(old.Path); e == nil && fi.Mode().IsRegular() && fi.Size() == old.Size && old.Size > 0 && (s.SHA256 == "" || strings.EqualFold(old.SHA256, s.SHA256)) {
			if old.ETag != "" {
				req.Header.Set("If-None-Match", old.ETag)
				conditional = true
			}
			if old.LastModified != "" {
				req.Header.Set("If-Modified-Since", old.LastModified)
				conditional = true
			}
		}
		client := http.Client{Transport: l.Transport, Timeout: 2 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		resp, e := client.Do(req)
		if e != nil {
			return old, ErrDownload
		}
		if resp.StatusCode == 304 && conditional {
			resp.Body.Close()
			if old.Size > s.MaxExpanded {
				return old, ErrSize
			}
			f, err := os.Open(old.Path)
			if err != nil {
				return old, ErrInvalid
			}
			hash := sha256.New()
			n, err := io.Copy(hash, io.LimitReader(f, old.Size+1))
			f.Close()
			if err != nil || n != old.Size || !strings.EqualFold(old.SHA256, fmt.Sprintf("%x", hash.Sum(nil))) || l.Validate(ctx, s.Format, old.Path) != nil {
				return old, ErrInvalid
			}
			if ctx.Err() != nil {
				return old, ctx.Err()
			}
			old.Checked = time.Now().UTC()
			return old, nil
		}
		if resp.StatusCode != 200 {
			resp.Body.Close()
			return old, ErrDownload
		}
		input = resp.Body
		v.ETag = resp.Header.Get("ETag")
		v.LastModified = resp.Header.Get("Last-Modified")
	}
	defer input.Close()
	raw := &io.LimitedReader{R: input, N: s.MaxDownload + 1}
	var data io.Reader = raw
	if s.Gzip {
		gz, e := gzip.NewReader(raw)
		if e != nil {
			return old, ErrInvalid
		}
		defer gz.Close()
		data = gz
	}
	f, e := os.CreateTemp(l.Dir, "candidate-*")
	if e != nil {
		return old, e
	}
	v.Path = f.Name()
	keep := false
	defer func() {
		if !keep {
			os.Remove(v.Path)
		}
	}()
	hash := sha256.New()
	n, e := io.Copy(io.MultiWriter(f, hash), io.LimitReader(data, s.MaxExpanded+1))
	closeErr := f.Close()
	if n > s.MaxExpanded || raw.N == 0 {
		return old, ErrSize
	}
	if e != nil || closeErr != nil || n == 0 {
		return old, ErrInvalid
	}
	v.Size = n
	v.SHA256 = fmt.Sprintf("%x", hash.Sum(nil))
	if s.SHA256 != "" && !strings.EqualFold(s.SHA256, v.SHA256) {
		return old, ErrInvalid
	}
	if ctx.Err() != nil {
		return old, ctx.Err()
	}
	if l.Validate(ctx, s.Format, v.Path) != nil {
		return old, ErrInvalid
	}
	if ctx.Err() != nil {
		return old, ctx.Err()
	}
	v.Checked = time.Now().UTC()
	keep = true
	return v, nil
}
