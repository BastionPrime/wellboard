package backup

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"time"

	"github.com/wellboard/wellboard/internal/store"
	"golang.org/x/crypto/pbkdf2"
)

// Public accepts only the schema-checked WB-03 profile with opaque refs.
func Public[P any](profile P, validate func(P) error) ([]byte, error) {
	if validate == nil || validate(profile) != nil {
		return nil, errors.New("invalid public profile")
	}
	data, err := json.Marshal(profile)
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil || string(fields["schema_version"]) != "1" {
		return nil, invalid
	}
	for k := range fields {
		switch k {
		case "schema_version", "id", "revision", "subscriptions", "servers", "server_groups", "wan_bindings", "devices", "device_groups", "services", "rule_sources", "rules", "default_action":
		default:
			return nil, invalid
		}
	}
	return data, nil
}

type Bundle struct {
	Schema       int               `json:"schema_version"`
	Product      string            `json:"product_version"`
	Created      time.Time         `json:"created_at"`
	Entities     json.RawMessage   `json:"entities"`
	Dependencies map[string][]byte `json:"dependencies"`
	Secrets      map[string][]byte `json:"secrets"`
}
type envelope struct {
	Format                  string
	Salt, Nonce, Ciphertext []byte
}

const format = "WB1-PBKDF2-SHA256-600000-AES256-GCM"

var invalid = errors.New("invalid backup or passphrase")

func (b Bundle) valid() bool {
	if b.Schema < 1 || b.Product == "" || b.Created.IsZero() || !json.Valid(b.Entities) {
		return false
	}
	for hash, data := range b.Dependencies {
		if store.Digest(data) != hash {
			return false
		}
	}
	return true
}

func key(password, salt []byte) (cipher.AEAD, error) {
	block, e := aes.NewCipher(pbkdf2.Key(password, salt, 600000, 32, sha256.New))
	if e != nil {
		return nil, e
	}
	return cipher.NewGCM(block)
}

func Seal(b Bundle, password []byte) ([]byte, error) {
	if len(password) == 0 || !b.valid() {
		return nil, invalid
	}
	raw, e := json.Marshal(b)
	if e != nil {
		return nil, e
	}
	if len(raw) > 128<<20 {
		return nil, store.ErrQuota
	}
	env := envelope{Format: format, Salt: make([]byte, 16), Nonce: make([]byte, 12)}
	if _, e = rand.Read(env.Salt); e != nil {
		return nil, e
	}
	if _, e = rand.Read(env.Nonce); e != nil {
		return nil, e
	}
	a, e := key(password, env.Salt)
	if e != nil {
		return nil, e
	}
	env.Ciphertext = a.Seal(nil, env.Nonce, raw, []byte(format))
	return json.Marshal(env)
}

func Open(data, password []byte) (Bundle, error) {
	var env envelope
	if len(password) == 0 || len(data) > 172<<20 || json.Unmarshal(data, &env) != nil || env.Format != format || len(env.Salt) != 16 || len(env.Nonce) != 12 {
		return Bundle{}, invalid
	}
	a, e := key(password, env.Salt)
	if e != nil {
		return Bundle{}, e
	}
	raw, e := a.Open(nil, env.Nonce, env.Ciphertext, []byte(format))
	var b Bundle
	if e != nil || json.Unmarshal(raw, &b) != nil || !b.valid() {
		return Bundle{}, invalid
	}
	return b, nil
}
