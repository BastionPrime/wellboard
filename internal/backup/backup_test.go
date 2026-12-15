package backup

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
	"time"
)

func TestExports(t *testing.T) {
	b, e := os.ReadFile("../../contracts/fixtures/acceptance-profile.json")
	if e != nil {
		t.Fatal(e)
	}
	allow := func(json.RawMessage) error { return nil }
	if _, e = Public(json.RawMessage(b), allow); e != nil {
		t.Fatal(e)
	}
	bad := bytes.Replace(b, []byte(`"type":`), []byte(`"raw":"secret","type":`), 1)
	if _, e = Public(json.RawMessage(bad), allow); e == nil {
		t.Fatal("nested secret")
	}
	pw := []byte("separate passphrase")
	enc, e := Seal(Bundle{Schema: 1, Product: "test", Created: time.Now(), Entities: b, Secrets: map[string][]byte{"key": []byte("canary-secret")}}, pw)
	if e != nil || bytes.Contains(enc, []byte("canary-secret")) {
		t.Fatal(e)
	}
	if _, e = Open(enc, []byte("wrong")); e == nil {
		t.Fatal("password")
	}
	if x, e := Open(enc, pw); e != nil || string(x.Secrets["key"]) != "canary-secret" {
		t.Fatal(e)
	}
	var env envelope
	json.Unmarshal(enc, &env)
	env.Ciphertext[0] ^= 1
	enc, _ = json.Marshal(env)
	if _, e = Open(enc, pw); e == nil {
		t.Fatal("tampering")
	}
}
