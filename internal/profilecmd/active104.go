package profilecmd

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/wellboard/wellboard/internal/coreclient"
	"github.com/wellboard/wellboard/internal/migration"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
)

type active104 struct {
	manager, core         int
	profile, digest, plan string
	revision              uint64
}

func activeProcesses104(raw []byte, ready string, same func(int, string) bool) (active104, error) {
	var services map[string]map[string]json.RawMessage
	var instances map[string]json.RawMessage
	if !model.ProcdJSON(raw, &services) || len(services) != 1 || json.Unmarshal(services["wellboard-core"]["instances"], &instances) != nil || len(instances) != 2 {
		return active104{}, errSetupConflict
	}
	read := func(name string, command ...string) int {
		var inst struct {
			PID     int
			Running bool
			Command []string
		}
		if json.Unmarshal(instances[name], &inst) != nil || !inst.Running || inst.PID <= 1 || !slices.Equal(inst.Command, command) || !same(inst.PID, command[0]) {
			return 0
		}
		return inst.PID
	}
	core := read("core", "/usr/bin/wellboard-core", "-d", "/var/run/wellboard", "-f", "/var/run/wellboard/config.yaml")
	manager := read("manager", "/usr/bin/wellboard", "serve")
	if core == 0 || manager == 0 || core == manager || strings.TrimSpace(ready) != strconv.Itoa(manager) {
		return active104{}, errSetupConflict
	}
	return active104{manager: manager, core: core}, nil
}

func ordinaryWAN104(run firewallRun104, network string) bool {
	if !wanNamePattern.MatchString(network) {
		return false
	}
	raw, err := run("/bin/ubus", "-t", "2", "call", "network.interface."+network, "status")
	var link struct {
		Up        bool
		Device    string                     `json:"l3_device"`
		Addresses []struct{ Address string } `json:"ipv4-address"`
	}
	if err != nil || json.Unmarshal(raw, &link) != nil || !link.Up || link.Device == "lo" || !wanNamePattern.MatchString(link.Device) {
		return false
	}
	raw, err = run("/sbin/ip", "-j", "-4", "route", "get", "192.0.2.1")
	var routes []struct{ Dev, Prefsrc string }
	if err != nil || json.Unmarshal(raw, &routes) != nil || len(routes) != 1 || routes[0].Dev != link.Device || routes[0].Prefsrc == "" {
		return false
	}
	for _, a := range link.Addresses {
		if a.Address == routes[0].Prefsrc {
			return true
		}
	}
	return false
}

func activeNetwork104(raw, plan []byte, j store.Journal, lan string, run firewallRun104) error {
	var status struct {
		Profile   string   `json:"profile_id"`
		Revision  uint64   `json:"revision"`
		Guards    bool     `json:"guards_ready"`
		Mesh      bool     `json:"mesh_ready"`
		Drift     *bool    `json:"drift"`
		Conflicts []string `json:"conflicts"`
		Up        []string `json:"wan_up"`
	}
	if !model.StrictJSON(raw, &status) || !status.Guards || status.Drift == nil || *status.Drift || status.Conflicts == nil || len(status.Conflicts) != 0 || status.Up == nil {
		return errSetupConflict
	}
	if j.Pending || j.Result != "COMMITTED" || len(j.History) == 0 || !model.ValidID(status.Profile) || status.Revision == 0 || status.Profile != j.History[0].ID || status.Revision != j.History[0].Revision {
		return errSetupConflict
	}
	type uplink struct{ Network string }
	var fields map[string]json.RawMessage
	var c network
	var devices []string
	var one, two uplink
	if json.Unmarshal(plan, &fields) != nil || !model.StrictJSON(fields["contract"], &c) || !c.FailClosed || c.ProfileID != status.Profile || c.Revision != status.Revision || !c.Standalone && !status.Mesh {
		return errSetupConflict
	}
	if json.Unmarshal(fields["lan"], &devices) != nil || len(devices) == 0 || json.Unmarshal(fields["wan1"], &one) != nil || one.Network == "" || json.Unmarshal(fields["wan2"], &two) != nil {
		return errSetupConflict
	}
	if lan != "" {
		for _, dev := range strings.Split(lan, ",") {
			if !slices.Contains(devices, dev) {
				return errSetupConflict
			}
		}
	}
	if c.WAN == nil {
		return errSetupConflict
	}
	for _, pinned := range c.WAN {
		if !slices.Contains(status.Up, pinned) {
			return errSetupConflict
		}
	}
	if len(status.Up) == 0 && (!c.Standalone || !(ordinaryWAN104(run, one.Network) || ordinaryWAN104(run, two.Network))) {
		return errSetupConflict
	}
	for _, up := range status.Up {
		if up == "" || up != one.Network && up != two.Network {
			return errSetupConflict
		}
	}
	return nil
}

func sameProcess104(pid int, path string) bool {
	base := "/proc/" + strconv.Itoa(pid)
	exe, err := os.Stat(base + "/exe")
	bin, e := os.Stat(path)
	ns, n := os.Stat(base + "/ns/net")
	self, s := os.Stat("/proc/self/ns/net")
	return err == nil && e == nil && n == nil && s == nil && os.SameFile(exe, bin) && os.SameFile(ns, self)
}

func readActive104() (active104, error) {
	if !migrationStartAllowed104(false) || cleanUCI104() != nil {
		return active104{}, errSetupConflict
	}
	lan, _, err := migration.PendingTransit104()
	if err != nil {
		return active104{}, errSetupConflict
	}
	ctx, cancel := context.WithTimeout(context.Background(), 22*time.Second)
	defer cancel()
	run := func(path string, args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, path, args...)
		cmd.WaitDelay = time.Second
		cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"}
		return cmd.Output()
	}
	for _, name := range []string{"nikki", "wellboard"} {
		raw, err := run("/bin/ubus", "-t", "2", "call", "service", "list", `{"name":"`+name+`"}`)
		if err != nil || !idleService104(name, raw) {
			return active104{}, errSetupConflict
		}
	}
	if out, err := run("/bin/pidof", "mihomo", "nikki-mihomo"); len(out) != 0 || err == nil {
		return active104{}, errSetupConflict
	} else if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 1 {
		return active104{}, errSetupConflict
	}
	raw, err := run("/bin/ubus", "-t", "2", "call", "service", "list", `{"name":"wellboard-core"}`)
	ready, e := os.ReadFile("/var/run/wellboard/manager.ready")
	if err != nil || e != nil {
		return active104{}, errSetupConflict
	}
	a, err := activeProcesses104(raw, string(ready), sameProcess104)
	if err != nil {
		return active104{}, err
	}
	out, err := run("/usr/bin/curl", "-q", "-fsS", "-m", "2", "--unix-socket", "/var/run/wellboard/core.sock", "http://localhost/version")
	var version struct{ Version string }
	if err != nil || json.Unmarshal(out, &version) != nil || version.Version == "" {
		return active104{}, errSetupConflict
	}
	v := store.Vault{Root: "/etc/wellboard/profiles"}
	j, err := v.Read()
	if err != nil || len(j.History) == 0 || v.Check(j.History) != nil {
		return active104{}, errSetupConflict
	}
	plan, err := os.ReadFile("/var/run/wellboard-net/current")
	if err != nil {
		return active104{}, errSetupConflict
	}
	status, err := run("/usr/share/wellboard/network", "status")
	if err != nil || activeNetwork104(status, plan, j, lan, run) != nil {
		return active104{}, errSetupConflict
	}
	tables, err := run("/usr/sbin/nft", "list", "tables")
	if err != nil || !activeTables104(string(tables)) {
		return active104{}, errSetupConflict
	}
	a.profile = j.History[0].ID
	a.revision = j.History[0].Revision
	a.digest = j.History[0].Digest
	a.plan = store.Digest(plan)
	return a, nil
}

func activeTables104(tables string) bool {
	found := false
	for _, line := range strings.Split(strings.TrimSpace(tables), "\n") {
		f := strings.Fields(line)
		if len(f) != 3 || f[0] != "table" || strings.ContainsAny(f[2], `"\`) || f[2] == "nikki" {
			return false
		}
		if f[2] == "wellboard" {
			if found || f[1] != "inet" {
				return false
			}
			found = true
		}
	}
	return found
}

func stableActive104(read func() (active104, error)) error {
	first, err := read()
	if err != nil {
		return err
	}
	second, err := read()
	if err != nil || first != second {
		return errSetupConflict
	}
	return nil
}

func probeActive104(read func() (active104, error), probe func(context.Context, uint64) error) error {
	before, err := read()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 18*time.Second)
	defer cancel()
	if before.revision == 0 || probe(ctx, before.revision) != nil || ctx.Err() != nil {
		return errSetupConflict
	}
	after, err := read()
	if err != nil || before != after {
		return errSetupConflict
	}
	return nil
}

func probeTraffic104() error {
	client := coreclient.New("/var/run/wellboard/core.sock")
	return probeActive104(readActive104, client.ProbeExits)
}
