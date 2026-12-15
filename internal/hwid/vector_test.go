package hwid

import (
	"encoding/hex"
	"os"
	"strings"
	"testing"
)

// v1.0.4: br-lan, lowercase ASCII MAC followed by decoded salt bytes.
func TestLegacyVector(t *testing.T) {
	salt := make([]byte, 32)
	for i := range salt {
		salt[i] = byte(i)
	}
	if ComputeHWID(" AA:Bb:CC:dd:EE:FF ", salt) != "1ED7CB8487C753AA95CE39D7685E8053" {
		t.Fatal("v1.0.4 HWID drift")
	}
}

func TestLegacyIdentityOnRestart(t *testing.T) {
	m := NewManager(t.TempDir(), true)
	salt := strings.Repeat("ff", 32)
	raw, _ := hex.DecodeString(salt)
	const id = "E6C05ABE29DE6DCED0A2186D5268CC08"
	if ComputeHWID(" 02:00:00:00:00:01\n", raw) != id {
		t.Fatal("binary salt vector")
	}
	record := id + "\n" + salt + "\n"
	if err := os.WriteFile(m.Path(), []byte(record), 0600); err != nil {
		t.Fatal(err)
	}
	m.MAC = "02:00:00:00:00:02"
	got, err := m.Load()
	if err != nil || got.HWID != id || got.Salt != salt {
		t.Fatal("identity changed")
	}
	if b, err := os.ReadFile(m.Path()); err != nil || string(b) != record {
		t.Fatal("stored identity changed")
	}
}
