package profilecmd

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

type manualDefault struct {
	Gateway string `json:"gateway"`
	Metric  uint32 `json:"metric"`
	Source  string `json:"prefsrc"`
}

type mwanDefault struct {
	manualDefault
	Table       json.Number `json:"table"`
	Device      string      `json:"dev"`
	Destination string      `json:"dst"`
	Flags       []string    `json:"flags"`
}

func discoverMWAN(ctx context.Context, devices [2]string) ([2]int, error) {
	var out [3][]byte
	for i, args := range [][]string{{"-4", "-N", "rule", "show"}, {"-4", "-j", "-N", "route", "show", "table", "all", "default"}, {"-6", "-j", "-N", "route", "show", "table", "all", "default"}} {
		data, err := exec.CommandContext(ctx, "/sbin/ip", args...).Output()
		if err != nil {
			return [2]int{}, err
		}
		out[i] = data
	}
	return mwanTables(devices, string(out[0]), out[1], out[2])
}

func mwanTables(devices [2]string, rules string, v4, v6 []byte) ([2]int, error) {
	var defaults [2][]mwanDefault
	for i, raw := range [][]byte{v4, v6} {
		if json.Unmarshal(raw, &defaults[i]) != nil || defaults[i] == nil {
			return [2]int{}, errSetupConflict
		}
	}
	byPriority := map[int][]string{}
	for _, line := range strings.Split(rules, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		pref, err := strconv.Atoi(strings.TrimSuffix(fields[0], ":"))
		if err != nil {
			return [2]int{}, errSetupConflict
		}
		byPriority[pref] = append(byPriority[pref], strings.Join(fields[1:], " "))
	}
	var tables [2]int
	for slot, dev := range devices {
		if slot == 1 && dev == "" {
			continue
		}
		if !wanNamePattern.MatchString(dev) || dev == "lo" || slot == 1 && dev == devices[0] {
			return [2]int{}, errSetupConflict
		}
		// With mask 0x3f00 the last three IDs are reserved by mwan3.
		for id := 1; id <= 60; id++ {
			input := byPriority[1000+id]
			match := fmt.Sprintf("from all iif %s lookup %d", dev, id)
			for _, selector := range input {
				if selector != match {
					continue
				}
				marked := byPriority[2000+id]
				if tables[slot] != 0 || len(input) != 1 || len(marked) != 1 || marked[0] != fmt.Sprintf("from all fwmark 0x%x/0x3f00 lookup %d", id<<8, id) {
					return [2]int{}, errSetupConflict
				}
				tables[slot] = id
			}
		}
		if tables[slot] == 0 {
			return [2]int{}, errSetupConflict
		}
		// The current site format shares a table number across families. Never
		// accept a default for another device under that number in either family.
		for family, routes := range defaults {
			found := false
			for _, r := range routes {
				if r.Table.String() != strconv.Itoa(tables[slot]) {
					continue
				}
				if found || r.Destination != "default" || r.Device != dev {
					return [2]int{}, errSetupConflict
				}
				for _, flag := range r.Flags {
					if flag == "linkdown" || flag == "dead" {
						return [2]int{}, errSetupConflict
					}
				}
				found = true
			}
			if family == 0 && !found {
				return [2]int{}, errSetupConflict
			}
		}
	}
	return tables, nil
}

func inspectManualTopology(ctx context.Context) (setupPreview, error) {
	p, err := inspectTopology(ctx)
	if err != nil {
		return setupPreview{}, err
	}
	for i, name := range []string{p.LAN, p.devices[0], p.devices[1]} {
		if name == "" && i == 2 {
			continue
		}
		link, err := net.InterfaceByName(name)
		if err != nil || link.Index <= 0 || link.Flags&net.FlagUp == 0 {
			return setupPreview{}, errManualNetwork
		}
		p.links[i] = link.Index
	}
	if !p.mwan {
		raw, err := os.ReadFile("/proc/net/route")
		if err != nil || p.WAN2 != "" {
			return setupPreview{}, errManualNetwork
		}
		p.defaults[0], err = manualMainDefault(raw, p.devices[0])
		if err != nil {
			return setupPreview{}, err
		}
	} else {
		raw, err := exec.CommandContext(ctx, "/sbin/ip", "-4", "-j", "-N", "route", "show", "table", "all", "default").Output()
		if err != nil {
			return setupPreview{}, err
		}
		var routes []mwanDefault
		if json.Unmarshal(raw, &routes) != nil {
			return setupPreview{}, errManualNetwork
		}
		for i, dev := range p.devices {
			if dev == "" {
				continue
			}
			found := false
			for _, route := range routes {
				if route.Table.String() != strconv.Itoa(p.tables[i]) {
					continue
				}
				if found || route.Device != dev || route.Destination != "default" {
					return setupPreview{}, errManualNetwork
				}
				for _, flag := range route.Flags {
					if flag == "linkdown" || flag == "dead" {
						return setupPreview{}, errManualNetwork
					}
				}
				found = true
				p.defaults[i] = route.manualDefault
			}
			if !found {
				return setupPreview{}, errManualNetwork
			}
		}
	}
	return p, ctx.Err()
}

func manualMainDefault(raw []byte, device string) (manualDefault, error) {
	var out manualDefault
	found := false
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		f := strings.Fields(line)
		if len(f) == 0 || f[0] == "Iface" {
			continue
		}
		if len(f) != 11 {
			return manualDefault{}, errManualNetwork
		}
		if f[1] != "00000000" || f[7] != "00000000" {
			continue
		}
		flags, e1 := strconv.ParseUint(f[3], 16, 16)
		metric, e2 := strconv.ParseUint(f[6], 10, 32)
		_, e3 := strconv.ParseUint(f[2], 16, 32)
		if found || f[0] != device || e1 != nil || e2 != nil || e3 != nil || len(f[2]) != 8 || flags&1 == 0 || flags&0x200 != 0 {
			return manualDefault{}, errManualNetwork
		}
		out = manualDefault{Gateway: f[2], Metric: uint32(metric)}
		found = true
	}
	if !found {
		return manualDefault{}, errManualNetwork
	}
	return out, nil
}
