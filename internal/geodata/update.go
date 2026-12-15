package geodata

import (
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Feed is per database, not per profile. An empty zone means UTC.
type Feed struct {
	Name, Kind, URL, Format, Zone string
	Enabled                       bool
	ManualOnly                    bool
	Weekdays                      []time.Weekday
	Hour, Minute                  int
	ETag, LastModified, SHA256    string
	LastSuccess                   time.Time
	Size                          int64
}

func (f Feed) Next(after time.Time) (time.Time, error) {
	if !f.Enabled || f.ManualOnly {
		return time.Time{}, nil
	}
	loc, err := time.LoadLocation(f.Zone)
	if err != nil {
		return time.Time{}, err
	}
	if f.Hour < 0 || f.Hour > 23 || f.Minute < 0 || f.Minute > 59 {
		return time.Time{}, fmt.Errorf("invalid schedule")
	}
	var days [7]bool
	if f.Weekdays != nil && len(f.Weekdays) == 0 {
		return time.Time{}, fmt.Errorf("empty weekday selection")
	}
	for _, d := range f.Weekdays {
		if d < time.Sunday || d > time.Saturday {
			return time.Time{}, fmt.Errorf("invalid weekday")
		}
		days[d] = true
	}
	a := after.In(loc)
	for day := 0; day <= 14; day++ {
		t := time.Date(a.Year(), a.Month(), a.Day()+day, f.Hour, f.Minute, 0, 0, loc)
		if (f.Weekdays == nil || days[t.Weekday()]) && t.After(a) && t.Hour() == f.Hour && t.Minute() == f.Minute {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("no next occurrence")
}
func (f Feed) ConditionalHeaders() http.Header {
	h := http.Header{}
	if f.ETag != "" {
		h.Set("If-None-Match", f.ETag)
	}
	if f.LastModified != "" {
		h.Set("If-Modified-Since", f.LastModified)
	}
	return h
}

// Serialize large transfers, including reader consumption. The caller supplies
// the transport and a format/Core validator; no unvalidated file is published.
var updateMu sync.Mutex

func (f *Feed) Install(path string, body io.Reader, headers http.Header, limit int64, expected string, validate func(string) error) error {
	updateMu.Lock()
	defer updateMu.Unlock()
	if limit < 1 || limit > 1<<30 || validate == nil {
		return fmt.Errorf("invalid limit or missing validator")
	}
	raw := &io.LimitedReader{R: body, N: limit + 1}
	var input io.Reader = raw
	switch headers.Get("Content-Encoding") {
	case "gzip":
		z, err := gzip.NewReader(raw)
		if err != nil {
			return err
		}
		defer z.Close()
		input = z
	case "", "identity":
	default:
		return fmt.Errorf("unsupported encoding")
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".geo-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, hash), io.LimitReader(input, limit+1))
	if err != nil {
		return err
	}
	if n == 0 || n > limit || raw.N == 0 {
		return fmt.Errorf("invalid database size")
	}
	digest := fmt.Sprintf("%x", hash.Sum(nil))
	if expected != "" && !strings.EqualFold(digest, expected) {
		return fmt.Errorf("checksum mismatch")
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if err = validate(tmp.Name()); err != nil {
		return err
	}
	if _, err = os.Stat(path); err == nil {
		backup := tmp.Name() + ".prev"
		if err = os.Link(path, backup); err != nil {
			return err
		}
		defer os.Remove(backup)
		if err = os.Rename(backup, path+".prev"); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if err = os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	f.LastSuccess = time.Now().UTC()
	f.SHA256 = digest
	f.Size = n
	f.ETag = headers.Get("ETag")
	f.LastModified = headers.Get("Last-Modified")
	return nil
}
