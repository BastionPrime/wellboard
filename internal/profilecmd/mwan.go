package profilecmd

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

type mwanDefault struct {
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
