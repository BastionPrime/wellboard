package profilecmd

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/wellboard/wellboard/internal/apply"
	"github.com/wellboard/wellboard/internal/cli"
	"github.com/wellboard/wellboard/internal/lan"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
)

var rebindSHA = regexp.MustCompile(`^[0-9a-f]{64}$`)

type rebindRequest struct {
	Plan     apply.Plan         `json:"plan"`
	Previous string             `json:"previous"`
	Current  string             `json:"current"`
	Bindings *map[string]string `json:"bindings,omitempty"`
}

func (h helper) verifyRebind(in io.Reader, returning bool) error {
	var req rebindRequest
	raw, err := io.ReadAll(io.LimitReader(in, 1<<20+1))
	if err != nil || len(raw) > 1<<20 || !model.StrictJSON(raw, &req) || req.Plan.Sources == nil || (req.Previous == req.Current) != returning || !rebindSHA.MatchString(req.Previous) || !rebindSHA.MatchString(req.Current) {
		return model.ErrProfile
	}
	p, err := cli.ReadProfile(bytes.NewReader(req.Plan.Profile))
	if err != nil || len(p.RuleSources) > len(req.Plan.Sources) {
		return model.ErrProfile
	}
	guests := map[netip.Addr]string{}
	live, err := h.rebindLeases(p, guests)
	if err != nil {
		return model.ErrProfile
	}
	build := func(inv lan.Inventory) ([]byte, network, error) {
		h.geo = new(requestGeo)
		c, err := h.compileInventory(p, req.Plan, inv)
		if err != nil {
			return nil, network{}, err
		}
		a, body, err := h.project(p, c, req.Plan.Sources)
		if err != nil {
			return nil, network{}, err
		}
		return body, a.Network, h.check(a, body)
	}
	current, network, err := build(live)
	if err != nil || store.Digest(current) != req.Current {
		return model.ErrProfile
	}
	if req.Bindings == nil {
		var fields struct {
			Bindings json.RawMessage `json:"bindings"`
		}
		if json.Unmarshal(raw, &fields) != nil || fields.Bindings != nil {
			return model.ErrProfile
		}
		if returning {
			return nil
		}
	}
	var old []byte
	var devices map[netip.Addr]string
	if req.Bindings != nil {
		devices = make(map[netip.Addr]string, len(*req.Bindings))
		for id, address := range *req.Bindings {
			ip, err := netip.ParseAddr(address)
			if err != nil || !rebindIPv4(ip) || ip.String() != address || devices[ip] != "" || !model.ValidID(id) {
				return model.ErrProfile
			}
			devices[ip] = id
		}
	} else {
		old, err = h.readRebindArtifact(req.Previous)
		if err != nil {
			return model.ErrProfile
		}
		var cfg struct {
			Devices map[netip.Addr]string `json:"devices"`
		}
		if json.Unmarshal(old, &cfg) != nil {
			return model.ErrProfile
		}
		devices = cfg.Devices
	}
	prior := maps.Clone(live)
	seen := make(map[string]bool, len(live))
	owners := make(map[netip.Addr]string, len(live))
	for id, d := range live {
		if len(d.Addresses) != 0 {
			owners[d.Addresses[0]] = id
		}
	}
	var released netip.Addr
	for ip, id := range devices {
		d, ok := live[id]
		if guest := guests[ip]; guest != "" {
			if released.IsValid() || !network.Standalone || owners[ip] != "" {
				return model.ErrProfile
			}
			for other, mac := range guests {
				if other != ip && mac == guest {
					return model.ErrProfile
				}
			}
			released = ip
		}
		if !ok || seen[id] || !rebindIPv4(ip) || (owners[ip] != "" && owners[ip] != id) {
			return model.ErrProfile
		}
		seen[id] = true
		d.Addresses = []netip.Addr{ip}
		prior[id] = d
	}
	var transitions int
	for id, d := range live {
		if !seen[id] {
			oldDevice := d
			oldDevice.Addresses = nil
			prior[id] = oldDevice
		}
		if seen[id] == (len(d.Addresses) > 0) {
			continue
		}
		transitions++
		if !network.Standalone || (transitions > 1 && req.Bindings == nil && len(devices) != 0) {
			return model.ErrProfile
		}
		expected := deviceGuard{MAC: lan.Identity(d.MACs[0])}
		if len(d.Addresses) > 0 {
			expected.IPv4 = d.Addresses[0].String()
		}
		if !slices.Contains(network.DeviceGuards, expected) {
			return model.ErrProfile
		}
	}
	rebuilt, priorNetwork, err := build(prior)
	if err != nil || store.Digest(rebuilt) != req.Previous || (req.Bindings == nil && !bytes.Equal(old, rebuilt)) {
		return model.ErrProfile
	}
	if released.IsValid() {
		id := devices[released]
		for other, d := range live {
			if other != id && !slices.Equal(d.Addresses, prior[other].Addresses) {
				return model.ErrProfile
			}
		}
		device := live[id]
		before := deviceGuard{MAC: lan.Identity(device.MACs[0]), IPv4: released.String()}
		after := deviceGuard{MAC: before.MAC}
		if len(device.Addresses) != 0 {
			after.IPv4 = device.Addresses[0].String()
		}
		if !priorNetwork.Standalone || !slices.Contains(priorNetwork.DeviceGuards, before) || !slices.Contains(network.DeviceGuards, after) {
			return model.ErrProfile
		}
	}
	return nil
}

func (h helper) readRebindArtifact(sha string) ([]byte, error) {
	const limit = 8 << 20
	f, err := os.OpenFile(filepath.Join(h.artifacts, sha+".json"), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, model.ErrProfile
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Mode() != 0600 || st.Size() < 1 || st.Size() > limit {
		return nil, model.ErrProfile
	}
	body, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(body)) != st.Size() || store.Digest(body) != sha {
		return nil, model.ErrProfile
	}
	return body, nil
}

func rebindIPv4(ip netip.Addr) bool { return ip.Is4() && ip.IsGlobalUnicast() }

// The normal lease reader keeps one address per MAC; rebind must detect
// ambiguity in the source records before that information is lost.
func (h helper) rebindLeases(p model.Profile, guests map[netip.Addr]string) (lan.Inventory, error) {
	ids := make(map[string]string, len(p.Devices))
	for _, d := range p.Devices {
		mac := lan.Identity(d.MAC)
		if mac == "" || ids[mac] != "" {
			return nil, model.ErrProfile
		}
		ids[mac] = d.ID
	}
	path := h.leases
	if path == "" {
		path = lan.LeaseFile
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return nil, model.ErrProfile
	}
	now := time.Now().Unix()
	out := make(lan.Inventory, len(ids))
	owners := make(map[netip.Addr]bool, len(ids))
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) == 0 {
			continue
		}
		if len(fields) < 3 {
			return nil, model.ErrProfile
		}
		expires, err := strconv.ParseInt(fields[0], 10, 64)
		if err != nil || expires < 0 {
			return nil, model.ErrProfile
		}
		if expires > 0 && expires < now {
			continue
		}
		mac := lan.Identity(fields[1])
		id := ids[mac]
		ip, err := netip.ParseAddr(fields[2])
		if mac == "" || err != nil || !rebindIPv4(ip) || owners[ip] || out[id].ID != "" {
			return nil, model.ErrProfile
		}
		owners[ip] = true
		if id == "" {
			guests[ip] = mac
			continue
		}
		out[id] = lan.Device{ID: id, MACs: []string{mac}, Addresses: []netip.Addr{ip}}
	}
	if sc.Err() != nil || len(ids) == 0 {
		return nil, model.ErrProfile
	}
	for mac, id := range ids {
		if _, ok := out[id]; !ok {
			out[id] = lan.Device{ID: id, MACs: []string{mac}}
		}
	}
	return out, nil
}
