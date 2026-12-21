package netclient

import (
	"context"
	"encoding/json"
	"io"
	"os/exec"
	"regexp"
	"slices"
	"time"
)

var networkName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,63}$`)

// A device may host multiple logical networks. Never pick the first one as a WAN.
func networkNames(raw []byte) map[string][]string {
	var dump struct {
		Interfaces []struct {
			Name   string `json:"interface"`
			Device string `json:"l3_device"`
			Up     bool   `json:"up"`
		} `json:"interface"`
	}
	if json.Unmarshal(raw, &dump) != nil || dump.Interfaces == nil {
		return nil
	}
	names := make(map[string][]string)
	for _, item := range dump.Interfaces {
		if !item.Up || item.Device == "" || item.Device == "lo" {
			continue
		}
		if len(item.Device) > 15 || !networkName.MatchString(item.Device) || !networkName.MatchString(item.Name) {
			return nil
		}
		names[item.Device] = append(names[item.Device], item.Name)
	}
	for device, list := range names {
		slices.Sort(list)
		names[device] = slices.Compact(list)
	}
	return names
}

func (Client) Networks(ctx context.Context) map[string][]string {
	ctx, cancel := context.WithTimeout(ctx, 450*time.Millisecond)
	defer cancel()
	return networkNames(readCommand(ctx, "/bin/ubus", "-t", "1", "call", "network.interface", "dump"))
}

func readCommand(ctx context.Context, path string, args ...string) []byte {
	cmd := exec.CommandContext(ctx, path, args...)
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil
	}
	if err = cmd.Start(); err != nil {
		return nil
	}
	const limit = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(pipe, limit+1))
	pipe.Close()
	if cmd.Wait() != nil || err != nil || len(raw) > limit {
		return nil
	}
	return raw
}
