package migration

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/model"
	shipped "github.com/wellboard/wellboard/templates"
)

func TestProvider104Input(t *testing.T) {
	for _, name := range []string{"ai", "dev", "ads", "streaming", "messengers"} {
		raw, err := shipped.Provider104(name)
		if err != nil {
			t.Fatal(err)
		}
		if data, err := parseProvider104(raw); err != nil || len(data) == 0 {
			t.Fatal(name)
		}
	}
	data, err := parseProvider104([]byte("payload: [Site.invalid, '+.zone.invalid', site.invalid]"))
	if err != nil || string(data) != "domain,site.invalid\nsuffix,zone.invalid\n" {
		t.Fatal("wrong normalization")
	}
	for _, bad := range []string{"", "payload: []", "payload: [a.invalid]\n---\npayload: [b.invalid]", "payload: [a.invalid]\npayload: [b.invalid]", "payload: [a.invalid, '*.zone.invalid']", "payload: ['.zone.invalid']", "payload: ['192.0.2.0/24']", "payload: ['suffix,site.invalid']", "payload: [1]", "payload: [a.invalid, null]", "payload: [&a a.invalid, *a]", "payload: ['a.invalid\nb.invalid']", "payload: [a.invalid]\nextra: a", "payload: [https://example.invalid/path]"} {
		if _, err := parseProvider104([]byte(bad)); err != ErrSnapshot {
			t.Error("malformed provider accepted")
		}
	}
}

func TestProvider104AtomicFailure(t *testing.T) {
	for _, name := range []string{"unknown", "../ads", "ai", "broken"} {
		root := t.TempDir()
		src := filepath.Join(root, "old")
		dest := filepath.Join(root, "out")
		archive := filepath.Join(root, "snapshot")
		if os.Chmod(root, 0700) != nil || os.MkdirAll(filepath.Join(src, "templates", "providers"), 0700) != nil {
			t.Fatal("setup")
		}
		state := `{"version":3,"settings":{"default_policy":{"type":"direct"}},"routes":[{"id":"rule","name":"Rule","enabled":true,"providers":["dev","` + name + `"],"target":{"type":"reject"}}]}`
		for file, value := range map[string]string{"state.json": state, "hwid": "synthetic-hwid-104\n" + strings.Repeat("ba", 32) + "\n", "templates/providers/ai.yaml": "payload: [new.invalid]", "templates/providers/broken.yaml": "payload: [good.invalid, 'BAD,ENTRY']"} {
			if err := os.WriteFile(filepath.Join(src, file), []byte(value), 0600); err != nil {
				t.Fatal(err)
			}
		}
		pass := []byte("synthetic-104-password")
		if _, err := Backup104(src, archive, pass); err != nil {
			t.Fatal(err)
		}
		if _, err := StageRoutes104(archive, dest, pass); err != ErrSnapshot {
			t.Fatal("partial import")
		}
		entries, err := os.ReadDir(root)
		if err != nil || len(entries) != 2 {
			t.Fatal("staging residue")
		}
	}
}

func TestProvider104RepeatedList(t *testing.T) {
	old := Staged{}
	old.Identity.HWID = "synthetic-hwid"
	old.Identity.Salt = strings.Repeat("ab", 32)
	r := model.Route{Providers: []string{"dev"}}
	old.State.Routes = []model.Route{r, r}
	var p model.Profile
	ids, err := stageProviders104(old, t.TempDir(), nil, &p)
	if err != nil || len(p.RuleSources) != 1 || ids["dev"] != p.RuleSources[0].ID {
		t.Fatal("duplicate list")
	}
}
