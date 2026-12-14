package migration

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/backup"
)

func TestProtectedImport(t *testing.T) {
	id := []byte("1234567890 " + strings.Repeat("ba", 32))
	data := []byte(`{"version":3,"unknown":true,"sources":[{"id":"s","url":"hidden-secret"}]}`)
	s, e := Import104(data, id, nil)
	if e != nil || s.Identity.HWID != "1234567890" || len(s.Review) < 2 {
		t.Fatal(e)
	}
	public, e := json.Marshal(s)
	if e != nil || bytes.Contains(public, []byte("hidden-secret")) {
		t.Fatal("secret in review")
	}
	pass := []byte("test passphrase")
	b, e := backup.Seal(s.Original, pass)
	if e != nil || bytes.Contains(b, []byte("hidden-secret")) {
		t.Fatal(e)
	}
	restored, e := backup.Open(b, pass)
	if e != nil || !bytes.Equal(restored.Secrets["identity"], id) || !bytes.Equal(restored.Entities, data) {
		t.Fatal(e)
	}
	if _, e = backup.Open(b, []byte("wrong")); e == nil {
		t.Fatal("bad password")
	}
	if _, e = Import104([]byte("{"), id, nil); e == nil {
		t.Fatal("bad json")
	}
}
