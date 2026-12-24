package profilecmd

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/wellboard/wellboard/internal/model"
)

// Only these two netifd records may lack an L3 device. Extra fields, including
// addresses and routes, or missing state flags invalidate the exception.
func inactiveSetupLink(raw []byte, name, device string) bool {
	var link struct {
		Name      string    `json:"interface"`
		Device    string    `json:"device"`
		Proto     string    `json:"proto"`
		Up        *bool     `json:"up"`
		Pending   *bool     `json:"pending"`
		Available *bool     `json:"available"`
		Autostart *bool     `json:"autostart"`
		Dynamic   *bool     `json:"dynamic"`
		Data      *struct{} `json:"data"`
	}
	if !model.StrictJSON(raw, &link) || link.Name != name || link.Device != device || link.Data == nil ||
		link.Up == nil || *link.Up || link.Dynamic == nil || *link.Dynamic ||
		link.Pending == nil || link.Available == nil || link.Autostart == nil {
		return false
	}
	switch name {
	case "docker":
		return device == "docker0" && link.Proto == "none" && !*link.Pending && !*link.Available && !*link.Autostart
	case "wan6":
		return device != "" && link.Proto == "dhcpv6" && *link.Pending && *link.Available && *link.Autostart
	}
	return false
}

func idleDockerBridge(dir string) (int, error) {
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(b))
	}
	index := read("ifindex")
	id, err := strconv.Atoi(index)
	if err != nil || id < 2 || strconv.Itoa(id) != index || read("operstate") != "down" || read("carrier") != "0" {
		return 0, errSetupConflict
	}
	if _, err := os.Lstat(filepath.Join(dir, "master")); !os.IsNotExist(err) {
		return 0, errSetupConflict
	}
	ports, err := os.ReadDir(filepath.Join(dir, "brif"))
	if err != nil || len(ports) != 0 || read("ifindex") != index {
		return 0, errSetupConflict
	}
	return id, nil
}
