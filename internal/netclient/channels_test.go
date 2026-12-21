package netclient

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestChannelEvidence(t *testing.T) {
	slots := []channelSlot{{"wan", 1}, {"wanb", 3}}
	links := `{"interface":[{"interface":"wan","up":true,"l3_device":"up1","ipv4-address":[{"address":"203.0.113.5"}]},{"interface":"wanb","up":false}]}`
	mw := `{"interfaces":{"wan":{"enabled":true,"running":true,"up":true,"tracking":"active","status":"offline","turn":4,"age":1,"track_ip":[{"ip":"private"}]}}}`
	route := func(mark string) []byte {
		if mark != "0x60000" {
			t.Fatal(mark)
		}
		return []byte(`[{"table":"1","dev":"up1","prefsrc":"203.0.113.5"}]`)
	}
	rows := channelSnapshot(slots, []byte(links), []byte(mw), route)
	if len(rows) != 2 || rows[0].Route != "matched" || rows[0].Link != "up" || rows[0].Tracking != "offline" || rows[1].Link != "down" || rows[1].Tracking != "unknown" {
		t.Fatal(rows)
	}
	raw, _ := json.Marshal(rows)
	if strings.Contains(string(raw), "private") || strings.Contains(string(raw), "203.0.") {
		t.Fatal("raw probe data exposed")
	}
	for _, tc := range []struct{ from, to, want string }{{"offline", "online", "online"}, {"active", "paused", "paused"}, {"active", "disabled", "disabled"}, {"active", "down", "unknown"}, {`"age":1`, `"age":91`, "unknown"}, {`"turn":4`, `"turn":0`, "unknown"}, {"offline", "invalid", "unknown"}, {mw, "", "unknown"}} {
		got := channelSnapshot(slots, []byte(links), []byte(strings.Replace(mw, tc.from, tc.to, 1)), route)[0]
		if got.Tracking != tc.want || got.Route != "matched" {
			t.Fatal(tc, got)
		}
	}
	got := channelSnapshot(slots, []byte(links), []byte(mw), func(string) []byte { return []byte(`[{"dev":"up2","table":3}]`) })[0]
	if got.Route != "mismatch" {
		t.Fatal(got)
	}
	if channelSnapshot(slots, nil, []byte(mw), route)[0].Tracking != "unknown" {
		t.Fatal("orphan status")
	}
}
