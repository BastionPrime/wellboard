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
