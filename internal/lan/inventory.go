package lan

import (
	"bufio"

	"io"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"
)

type Observation struct {
	MAC, Interface, Hostname string
	IP                       netip.Addr
}
type Device struct {
	ID, Name, Hostname       string
	MACs, Interfaces, Groups []string
	Addresses                []netip.Addr
	LastSeen                 time.Time
	Online                   bool
}
type Inventory map[string]Device

func Identity(mac string) string {
	m, err := net.ParseMAC(mac)
	if err != nil || len(m) != 6 || m[0]&1 != 0 || m.String() == "00:00:00:00:00:00" {
		return ""
	}
	return m.String()
}

// Snapshot rebuilds address bindings from live observations only. Conflicting
// ownership quarantines the address instead of choosing a winner by input order.
func Snapshot(previous Inventory, live []Observation, now time.Time) Inventory {
	out := Inventory{}
	ids := map[string]string{}
	names := map[string]string{}
	owners := map[netip.Addr]string{}
	for id, d := range previous {
		d.ID = id
		d.Online = false
		d.Addresses = nil
		d.Interfaces = nil
		out[id] = d
		for _, m := range d.MACs {
			mac := Identity(m)
			if old, ok := ids[mac]; ok && old != id {
				ids[mac] = ""
			} else {
				ids[mac] = id
			}
		}
	}
	for _, o := range live {
		mac := Identity(o.MAC)
		if mac == "" {
			continue
		}
		id, ok := ids[mac]
		if !ok {
			id = "lan-" + strings.ReplaceAll(mac, ":", "")
			if _, reserved := previous[id]; reserved {
				continue
			}
		}
		if id == "" {
			continue
		}
		d := out[id]
		d.ID = id
		d.Online = true
		d.LastSeen = now
		if !ok {
			d.MACs = []string{mac}
		}
		if o.Hostname != "" && (names[id] == "" || o.Hostname < names[id]) {
			names[id] = o.Hostname
			d.Hostname = o.Hostname
		}
		if o.Interface != "" {
			d.Interfaces = append(d.Interfaces, o.Interface)
		}
		out[id] = d
		ip := o.IP.Unmap()
		if !ip.IsGlobalUnicast() || ip.Zone() != "" {
			continue
		}
		if old, exists := owners[ip]; exists && old != id {
			owners[ip] = ""
		} else {
			owners[ip] = id
		}
	}
	for ip, id := range owners {
		if id != "" {
			d := out[id]
			d.Addresses = append(d.Addresses, ip)
			out[id] = d
		}
	}
	for id, d := range out {
		slices.SortFunc(d.Addresses, netip.Addr.Compare)
		slices.Sort(d.Interfaces)
		d.Interfaces = slices.Compact(d.Interfaces)
		out[id] = d
	}
	return out
}

// Neighbors reads ip neigh (IPv4 ARP and IPv6 NDP); stale entries cannot
// authorize a client. Wi-Fi associations may also supply MAC-only observations.
func Neighbors(r io.Reader) ([]Observation, error) {
	var out []Observation
	s := bufio.NewScanner(r)
	for s.Scan() {
		f := strings.Fields(s.Text())
		if len(f) < 6 || f[1] != "dev" || f[3] != "lladdr" || !slices.Contains([]string{"REACHABLE", "PERMANENT"}, f[len(f)-1]) {
			continue
		}
		ip, err := netip.ParseAddr(f[0])
		if err == nil {
			out = append(out, Observation{MAC: f[4], Interface: f[2], IP: ip})
		}
	}
	return out, s.Err()
}
func (r *Reader) Discover(previous Inventory, extra []Observation) (Inventory, error) {
	leases, err := r.Devices()
	if err != nil {
		return nil, err
	}
	obs := slices.Clone(extra)
	for _, d := range leases {
		ip, err := netip.ParseAddr(d.IP)
		if err == nil {
			obs = append(obs, Observation{MAC: d.MAC, IP: ip, Hostname: d.Hostname})
		}
	}
	return Snapshot(previous, obs, r.now()), nil
}
