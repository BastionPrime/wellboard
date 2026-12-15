package geodata

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestInstallAndSchedule(t *testing.T) {
	f := Feed{Enabled: true, Hour: 3}
	a, e := f.Next(time.Unix(0, 0))
	f.Hour = 7
	b, err := f.Next(time.Unix(0, 0))
	if e != nil || err != nil || b.Sub(a) != 4*time.Hour {
		t.Fatal(a, b, e, err)
	}
	path := filepath.Join(t.TempDir(), "geo.dat")
	check := func(p string) error {
		b, e := os.ReadFile(p)
		if e != nil || !strings.HasPrefix(string(b), "ok") {
			return errors.New("format")
		}
		return nil
	}
	for _, s := range []string{"ok1", "ok2", "bad", "ok oversized"} {
		err = f.Install(path, strings.NewReader(s), nil, 4, "", check)
		if (err == nil) != (s == "ok1" || s == "ok2") {
			t.Fatal(s, err)
		}
	}
	for name, want := range map[string]string{path: "ok2", path + ".prev": "ok1"} {
		b, e := os.ReadFile(name)
		if e != nil || string(b) != want {
			t.Fatal(string(b), e)
		}
	}
}

func TestWeekdaySchedule(t *testing.T) {
	f := Feed{Enabled: true, Hour: 4, Minute: 20, Weekdays: []time.Weekday{time.Wednesday}}
	now := time.Date(2026, 12, 16, 4, 20, 0, 0, time.UTC)
	if next, err := f.Next(now); err != nil || !next.Equal(now.AddDate(0, 0, 7)) {
		t.Fatal(next, err)
	}
	f.Weekdays = []time.Weekday{}
	if _, err := f.Next(now); err == nil {
		t.Fatal("accepted empty week")
	}
	f.ManualOnly = true
	if next, err := f.Next(now); err != nil || !next.IsZero() {
		t.Fatal(next, err)
	}
}
