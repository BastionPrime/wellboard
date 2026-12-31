package profilecmd

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const manualPeerNS = "wbclient"
const manualPeerPort = "wbprobe"
const manualPeerResult = "wb-lan-verified\n"
const manualPeerMiss = "wb-lan-probe-miss\n"
const manualPeerMissExit = 42

type manualPeer struct {
	bridge                                    string
	bridgeIndex, portIndex, clientIndex, nsid int
	gateway                                   netip.Prefix
}

func manualHostPrefix(p netip.Prefix) bool {
	if !p.IsValid() || !p.Addr().Is4() || !p.Addr().IsPrivate() || p.Bits() < 8 || p.Bits() > 30 {
		return false
	}
	ip := p.Addr().As4()
	mask := ^uint32(0) >> p.Bits()
	host := binary.BigEndian.Uint32(ip[:]) & mask
	return host != 0 && host != mask
}

func manualLANBridge(raw []byte, gateway netip.Addr) (string, netip.Prefix, error) {
	var dump struct {
		Links []struct {
			setupInterface
			Addresses []struct {
				Address string
				Mask    int
			} `json:"ipv4-address"`
		} `json:"interface"`
	}
	var prefix netip.Prefix
	if !gateway.Is4() || !gateway.IsPrivate() || len(raw) > 1<<20 || json.Unmarshal(raw, &dump) != nil {
		return "", prefix, errSetupConflict
	}
	name := ""
	for _, l := range dump.Links {
		if l.Name != "lan" {
			continue
		}
		if name != "" || !l.Up || !wanNamePattern.MatchString(l.Device) || l.Device == "lo" {
			return "", netip.Prefix{}, errSetupConflict
		}
		name = l.Device
		for _, a := range l.Addresses {
			if a.Address != gateway.String() {
				continue
			}
			if prefix.IsValid() || a.Mask < 8 || a.Mask > 30 {
				return "", netip.Prefix{}, errSetupConflict
			}
			prefix = netip.PrefixFrom(gateway, a.Mask)
		}
	}
	if !manualHostPrefix(prefix) || name == "" {
		return "", netip.Prefix{}, errSetupConflict
	}
	for _, l := range dump.Links {
		if l.Name != "lan" && l.Device == name {
			return "", netip.Prefix{}, errSetupConflict
		}
	}
	return name, prefix, nil
}

func (p *manualPeer) bind(link, namespaces []byte) error {
	var ports []struct {
		Index  int    `json:"ifindex"`
		Peer   int    `json:"link_index"`
		NS     *int   `json:"link_netnsid"`
		Name   string `json:"ifname"`
		Master string
		Flags  []string
		Info   struct {
			Kind  string                 `json:"info_kind"`
			Slave string                 `json:"info_slave_kind"`
			Data  struct{ State string } `json:"info_slave_data"`
		} `json:"linkinfo"`
	}
	var networks []struct {
		Name string
		ID   *int
	}
	if json.Unmarshal(link, &ports) != nil || len(ports) != 1 || json.Unmarshal(namespaces, &networks) != nil {
		return errSetupConflict
	}
	v := ports[0]
	if v.Index <= 1 || v.Peer <= 1 || v.Name != manualPeerPort || v.Master != p.bridge || v.NS == nil || *v.NS < 0 || v.Info.Kind != "veth" || v.Info.Slave != "bridge" || v.Info.Data.State != "forwarding" || !slices.Contains(v.Flags, "UP") || !slices.Contains(v.Flags, "LOWER_UP") {
		return errSetupConflict
	}
	matched := false
	for _, n := range networks {
		if n.Name == manualPeerNS {
			if matched || n.ID == nil || *n.ID != *v.NS {
				return errSetupConflict
			}
			matched = true
		}
	}
	if !matched {
		return errSetupConflict
	}
	p.portIndex, p.clientIndex, p.nsid = v.Index, v.Peer, *v.NS
	return nil
}

func readManualPeer(ctx context.Context, gateway netip.Addr) (manualPeer, error) {
	var p manualPeer
	dump, err := trialCommand(ctx, "/bin/ubus", "-t", "2", "call", "network.interface", "dump").Output()
	if err != nil {
		return p, errSetupConflict
	}
	p.bridge, p.gateway, err = manualLANBridge(dump, gateway)
	if err != nil {
		return p, err
	}
	bridge, err := net.InterfaceByName(p.bridge)
	if err != nil || bridge.Index <= 1 || bridge.Flags&net.FlagUp == 0 {
		return p, errSetupConflict
	}
	p.bridgeIndex = bridge.Index
	addrs, err := bridge.Addrs()
	if err != nil || !slices.ContainsFunc(addrs, func(a net.Addr) bool { return a.String() == p.gateway.String() }) {
		return p, errSetupConflict
	}
	port, err := trialCommand(ctx, "/sbin/ip", "-j", "-d", "link", "show", "dev", manualPeerPort).Output()
	if err != nil {
		return p, errSetupConflict
	}
	ns, err := trialCommand(ctx, "/sbin/ip", "-j", "netns", "list").Output()
	if err != nil || p.bind(port, ns) != nil {
		return p, errSetupConflict
	}
	return p, ctx.Err()
}

type manualReturnPeer struct {
	manualPeer
	client netip.Prefix
}

func (p manualPeer) returnPeer(raw []byte) (manualReturnPeer, error) {
	var links []struct {
		Index int    `json:"ifindex"`
		Name  string `json:"ifname"`
		Flags []string
		Addrs []struct {
			Family, Local, Scope string
			Bits                 int `json:"prefixlen"`
		} `json:"addr_info"`
	}
	if len(raw) > 1<<20 || json.Unmarshal(raw, &links) != nil || len(links) != 1 || !manualHostPrefix(p.gateway) {
		return manualReturnPeer{}, errSetupConflict
	}
	link := links[0]
	if p.clientIndex <= 1 || link.Index != p.clientIndex || link.Name != manualPeerNS || !slices.Contains(link.Flags, "UP") || !slices.Contains(link.Flags, "LOWER_UP") || len(link.Addrs) != 1 {
		return manualReturnPeer{}, errSetupConflict
	}
	a := link.Addrs[0]
	addr, err := netip.ParseAddr(a.Local)
	if err != nil || a.Family != "inet" || a.Scope != "global" || a.Bits != p.gateway.Bits() || !p.gateway.Contains(addr) || addr == p.gateway.Addr() {
		return manualReturnPeer{}, errSetupConflict
	}
	prefix := netip.PrefixFrom(addr, a.Bits)
	if !manualHostPrefix(prefix) {
		return manualReturnPeer{}, errSetupConflict
	}
	return manualReturnPeer{p, prefix}, nil
}

func readManualReturnPeer(ctx context.Context, gateway netip.Addr, ns *os.File) (manualReturnPeer, error) {
	var fs unix.Statfs_t
	if ctx == nil || ctx.Err() != nil || ns == nil || unix.Fstatfs(int(ns.Fd()), &fs) != nil || fs.Type != unix.NSFS_MAGIC || sameManualFile("/proc/self/ns/net", ns) {
		return manualReturnPeer{}, errSetupConflict
	}
	p, err := readManualPeer(ctx, gateway)
	if err != nil || !manualPeerFilesOK() || !sameManualFile(manualPeerPath, ns) {
		return manualReturnPeer{}, errSetupConflict
	}
	raw, err := trialCommand(ctx, "/sbin/ip", "-n", manualPeerNS, "-j", "-4", "addr", "show", "dev", manualPeerNS).Output()
	if err != nil || ctx.Err() != nil || !manualPeerFilesOK() || !sameManualFile(manualPeerPath, ns) {
		return manualReturnPeer{}, errSetupConflict
	}
	return p.returnPeer(raw)
}

func sameManualFile(path string, file *os.File) bool {
	a, e := os.Stat(path)
	b, err := file.Stat()
	return e == nil && err == nil && os.SameFile(a, b)
}

const manualPeerPath = "/var/run/netns/" + manualPeerNS

func manualPeerFilesOK() bool {
	var dir, file unix.Stat_t
	if unix.Lstat("/var/run/netns", &dir) != nil || dir.Mode&unix.S_IFMT != unix.S_IFDIR || dir.Uid != 0 || dir.Mode&0022 != 0 ||
		unix.Lstat(manualPeerPath, &file) != nil || file.Mode&unix.S_IFMT != unix.S_IFREG || file.Uid != 0 || file.Mode&0022 != 0 {
		return false
	}
	_, err := os.Lstat("/etc/netns/" + manualPeerNS)
	return os.IsNotExist(err)
}

func manualRouterNamespace() bool {
	initial, err := os.Stat("/proc/1/ns/net")
	self, e := os.Stat("/proc/self/ns/net")
	return err == nil && e == nil && os.SameFile(initial, self)
}

// The operator owns the preconfigured peer. Never guess a free LAN address or change the bridge.
func probeManualPeer(ctx context.Context, gateway netip.Addr) error {
	if ctx == nil || ctx.Err() != nil || !gateway.Is4() || !gateway.IsPrivate() || !manualRouterNamespace() || !manualPeerFilesOK() {
		return errManualInternet
	}
	ns, err := os.OpenFile(manualPeerPath, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return errManualInternet
	}
	defer ns.Close()
	var fs unix.Statfs_t
	if unix.Fstatfs(int(ns.Fd()), &fs) != nil || fs.Type != unix.NSFS_MAGIC || sameManualFile("/proc/self/ns/net", ns) {
		return errManualInternet
	}
	exe, err := os.Open("/proc/self/exe")
	if err != nil {
		return errManualInternet
	}
	defer exe.Close()
	before, err := readManualPeer(ctx, gateway)
	if err != nil || !manualPeerFilesOK() || !sameManualFile(manualPeerPath, ns) {
		return errManualInternet
	}
	cmd := trialCommand(ctx, "/sbin/ip", "netns", "exec", manualPeerNS, "/proc/self/fd/3", manualPeerCommand, before.gateway.String(), strconv.Itoa(before.clientIndex), strconv.Itoa(before.portIndex))
	cmd.Dir = "/"
	cmd.ExtraFiles = []*os.File{exe, ns}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, runErr := cmd.Output()
	result := manualPeerOutcome(runErr, out, stderr.Bytes())
	if result == errManualInternet || ctx.Err() != nil {
		return errManualInternet
	}
	after, err := readManualPeer(ctx, gateway)
	if err != nil || before != after || !manualPeerFilesOK() || !sameManualFile(manualPeerPath, ns) || ctx.Err() != nil {
		return errManualInternet
	}
	return result
}

func manualPeerExit(err error, out io.Writer) int {
	if out == nil {
		return 1
	}
	code, marker := 0, manualPeerResult
	switch err {
	case nil:
	case errManualProbeMiss:
		code, marker = manualPeerMissExit, manualPeerMiss
	default:
		return 1
	}
	if n, err := io.WriteString(out, marker); err != nil || n != len(marker) {
		return 1
	}
	return code
}

func manualPeerOutcome(err error, out, stderr []byte) error {
	if len(stderr) != 0 {
		return errManualInternet
	}
	if err == nil && string(out) == manualPeerResult {
		return nil
	}
	if exit, ok := err.(*exec.ExitError); ok && exit.ExitCode() == manualPeerMissExit && string(out) == manualPeerMiss {
		return errManualProbeMiss
	}
	return errManualInternet
}

func runManualPeer(args []string) error {
	if len(args) != 3 || os.Getuid() != 0 || os.Geteuid() != 0 || os.Getppid() <= 1 {
		return errManualInternet
	}
	gateway, err := netip.ParsePrefix(args[0])
	if err != nil || !manualHostPrefix(gateway) {
		return errManualInternet
	}
	exe, ns := os.NewFile(3, "recovery"), os.NewFile(4, "lan")
	if exe == nil || ns == nil {
		return errManualInternet
	}
	defer exe.Close()
	defer ns.Close()
	ppid := os.Getppid()
	parent := "/proc/" + strconv.Itoa(ppid)
	var client netip.Prefix
	check := func() bool {
		initial, err := os.Stat("/proc/1/ns/net")
		router, e := os.Stat(parent + "/ns/net")
		if err != nil || e != nil || !os.SameFile(initial, router) || os.Getppid() != ppid ||
			!sameManualFile("/proc/self/exe", exe) || !sameManualFile(parent+"/exe", exe) ||
			!sameManualFile("/proc/self/ns/net", ns) || sameManualFile("/proc/1/ns/net", ns) {
			return false
		}
		for i, file := range []string{"ifindex", "iflink"} {
			value, e := os.ReadFile("/sys/class/net/wbclient/" + file)
			if e != nil || strings.TrimSpace(string(value)) != args[i+1] {
				return false
			}
		}
		link, e := net.InterfaceByName("wbclient")
		if e != nil {
			return false
		}
		addrs, e := link.Addrs()
		if e != nil {
			return false
		}
		var current netip.Prefix
		for _, a := range addrs {
			prefix, err := netip.ParsePrefix(a.String())
			if err != nil {
				return false
			}
			if prefix.Addr().Is4() {
				if current.IsValid() || !manualHostPrefix(prefix) || prefix.Masked() != gateway.Masked() || prefix == gateway {
					return false
				}
				current = prefix
			}
		}
		if !current.IsValid() || (client.IsValid() && current != client) {
			return false
		}
		client = current
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 11*time.Second)
	defer cancel()
	if !check() {
		return errManualInternet
	}
	probeErr := manualLANInternet(ctx, gateway.Addr())
	if !check() || ctx.Err() != nil {
		return errManualInternet
	}
	return probeErr
}
