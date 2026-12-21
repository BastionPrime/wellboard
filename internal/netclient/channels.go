package netclient

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"strconv"
	"time"

	c "github.com/wellboard/wellboard/internal/contracts"
)

type channelSlot struct {
	Network string `json:"network"`
	Table   int    `json:"table"`
}
type livePlan struct {
	Contract struct {
		ID       string `json:"profile_id"`
		Revision uint64 `json:"revision"`
	} `json:"contract"`
	First  channelSlot  `json:"wan1"`
	Second *channelSlot `json:"wan2"`
}
type linkInfo struct {
	Network   string `json:"interface"`
	Device    string `json:"l3_device"`
	Up        *bool  `json:"up"`
	Addresses []struct {
		Address string `json:"address"`
	} `json:"ipv4-address"`
}
type tracker struct {
	Enabled  bool   `json:"enabled"`
	Running  bool   `json:"running"`
	Up       bool   `json:"up"`
	Tracking string `json:"tracking"`
	Status   string `json:"status"`
	Age      *int   `json:"age"`
	Turn     int    `json:"turn"`
}

func (t tracker) state() string {
	if t.Tracking == "disabled" || t.Tracking == "paused" {
		return t.Tracking
	}
	if !t.Enabled || !t.Running || !t.Up || t.Tracking != "active" || t.Turn < 1 || t.Age == nil || *t.Age < 0 || *t.Age > 90 {
		return "unknown"
	}
	switch t.Status {
	case "online", "offline", "connecting", "disconnecting":
		return t.Status
	}
	return "unknown"
}

func routeEvidence(raw []byte, link linkInfo, table int) string {
	var routes []struct {
		Device string      `json:"dev"`
		Table  json.Number `json:"table"`
		Source string      `json:"prefsrc"`
	}
	if json.Unmarshal(raw, &routes) != nil || len(routes) != 1 {
		return "unknown"
	}
	r := routes[0]
	if r.Device != link.Device || r.Table.String() != strconv.Itoa(table) {
		return "mismatch"
	}
	for _, a := range link.Addresses {
		if a.Address != "" && r.Source == a.Address {
			return "matched"
		}
	}
	return "unknown"
}

func channelSnapshot(slots []channelSlot, links, monitoring []byte, route func(string) []byte) []c.WANChannel {
	var dump struct {
		Interfaces []linkInfo `json:"interface"`
	}
	if json.Unmarshal(links, &dump) != nil {
		dump.Interfaces = nil
	}
	var mw struct {
		Interfaces map[string]tracker `json:"interfaces"`
	}
	if json.Unmarshal(monitoring, &mw) != nil {
		mw.Interfaces = nil
	}
	var out []c.WANChannel
	for i, slot := range slots {
		row := c.WANChannel{Network: slot.Network, Link: "unknown", Route: "unknown", Tracking: "unknown"}
		var link linkInfo
		count := 0
		for _, l := range dump.Interfaces {
			if l.Network == slot.Network {
				link = l
				count++
			}
		}
		if count == 1 && link.Up != nil {
			if !*link.Up {
				row.Link = "down"
				row.Route = "down"
			} else if networkName.MatchString(link.Device) && len(link.Device) <= 15 && link.Device != "lo" {
				row.Link = "up"
				row.Route = routeEvidence(route([2]string{"0x60000", "0xa0000"}[i]), link, slot.Table)
				row.Tracking = mw.Interfaces[slot.Network].state()
			}
		}
		out = append(out, row)
	}
	return out
}

func (Client) Channels(ctx context.Context, id string, revision uint64) []c.WANChannel {
	const dir = "/var/run/wellboard-net/"
	active := func() bool {
		b, e := os.ReadFile(dir + "phase")
		return e == nil && string(bytes.TrimSpace(b)) == "active"
	}
	if !active() {
		return nil
	}
	raw, err := os.ReadFile(dir + "current")
	var plan livePlan
	if err != nil || len(raw) > 1<<20 || json.Unmarshal(raw, &plan) != nil || plan.Contract.ID != id || plan.Contract.Revision != revision {
		return nil
	}
	slots := []channelSlot{plan.First}
	if plan.Second != nil {
		if plan.Second.Network == plan.First.Network || plan.Second.Table == plan.First.Table {
			return nil
		}
		slots = append(slots, *plan.Second)
	}
	for _, slot := range slots {
		if !networkName.MatchString(slot.Network) || slot.Table < 1 || slot.Table > 252 || slot.Table == 196 || slot.Table == 200 {
			return nil
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	links := readCommand(ctx, "/bin/ubus", "-t", "1", "call", "network.interface", "dump")
	monitorCtx, stop := context.WithTimeout(ctx, 100*time.Millisecond)
	monitoring := readCommand(monitorCtx, "/bin/ubus", "-t", "1", "call", "mwan3", "status", `{"section":"interfaces"}`)
	stop()
	rows := channelSnapshot(slots, links, monitoring, func(mark string) []byte {
		return readCommand(ctx, "/sbin/ip", "-4", "-j", "-N", "route", "get", "203.0.113.1", "mark", mark)
	})
	again, err := os.ReadFile(dir + "current")
	if err != nil || !bytes.Equal(again, raw) || !active() {
		return nil
	}
	return rows
}
