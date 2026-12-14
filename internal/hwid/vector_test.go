package hwid

import "testing"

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
