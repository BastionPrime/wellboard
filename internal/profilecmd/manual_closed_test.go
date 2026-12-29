package profilecmd

import (
	"bytes"
	"strings"
	"testing"
)

func TestInspectClosedStopArguments(t *testing.T) {
	const cmd = "migrate-manual-inspect-closed-stop"
	id := strings.Repeat("a", 32)
	for _, args := range [][]string{nil, {""}, {id, "force"}, {strings.ToUpper(id)}, {id[1:]}, {"../" + id}} {
		var out bytes.Buffer
		rc, handled := ManualRecoveryCommand(append([]string{cmd}, args...), &out)
		if !handled || rc != 1 || !strings.Contains(out.String(), `"error":"invalid"`) || strings.Contains(out.String(), id) {
			t.Fatal("invalid closed inspection was not refused")
		}
	}
}
