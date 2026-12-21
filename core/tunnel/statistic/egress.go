package statistic

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/netip"
	"os/exec"
	"regexp"
	"time"

	N "github.com/metacubex/mihomo/common/net"
)

type pathKey struct{ local, remote netip.AddrPort }

type udpTransport interface {
	UDPTransport() (uint16, netip.AddrPort)
}

func udpKey(port uint16, peer netip.AddrPort) pathKey {
	if port == 0 || !peer.IsValid() || peer.Port() == 0 || peer.Addr().Zone() != "" || !peer.Addr().IsGlobalUnicast() {
		return pathKey{}
	}
	ip := peer.Addr().Unmap()
	source := netip.IPv6Unspecified()
	if ip.Is4() {
		source = netip.IPv4Unspecified()
	}
	return pathKey{netip.AddrPortFrom(source, port), netip.AddrPortFrom(ip, peer.Port())}
}

type pathSample struct {
	device string
	oldest time.Time
}

func transportKey(conn net.Conn) pathKey {
	tcp, ok := N.FindUpstream[*net.TCPConn](conn, nil)
	if !ok || tcp == nil {
		return pathKey{}
	}
	local, ok := tcp.LocalAddr().(*net.TCPAddr)
	if !ok || local == nil {
		return pathKey{}
	}
	remote, ok := tcp.RemoteAddr().(*net.TCPAddr)
	if !ok || remote == nil {
		return pathKey{}
	}
	return pathKey{netip.AddrPortFrom(local.AddrPort().Addr().Unmap(), uint16(local.Port)), netip.AddrPortFrom(remote.AddrPort().Addr().Unmap(), uint16(remote.Port))}
}

var deviceName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,14}$`)

type pathElement struct {
	Elem struct {
		Val struct {
			Concat []json.RawMessage `json:"concat"`
		} `json:"val"`
		Expires *int `json:"expires"`
	} `json:"elem"`
}

func parsePaths(raw []byte, name string, before time.Time) map[pathKey]pathSample {
	udp := name == "udp_path4" || name == "udp_path6"
	if !udp && name != "tcp_path4" && name != "tcp_path6" {
		return nil
	}
	var dump struct {
		Nftables []struct {
			Set *struct {
				Family, Table, Name string
				Timeout, Size       int
				Elem                []pathElement
			}
		}
	}
	if json.Unmarshal(raw, &dump) != nil {
		return nil
	}
	var paths map[pathKey]pathSample
	for _, entry := range dump.Nftables {
		set := entry.Set
		if set == nil {
			continue
		}
		if paths != nil || set.Family != "inet" || set.Table != "wellboard" || set.Name != name || set.Timeout != 8 || set.Size != 1024 || len(set.Elem) > 1024 {
			return nil
		}
		paths = make(map[pathKey]pathSample, len(set.Elem))
		for _, item := range set.Elem {
			parts := item.Elem.Val.Concat
			ttl := item.Elem.Expires
			if len(parts) != 5 || ttl == nil || *ttl < 0 || *ttl > 8 {
				return nil
			}
			var local, remote netip.Addr
			var lp, rp uint16
			var device string
			if json.Unmarshal(parts[0], &local) != nil || json.Unmarshal(parts[1], &lp) != nil || json.Unmarshal(parts[2], &remote) != nil || json.Unmarshal(parts[3], &rp) != nil || json.Unmarshal(parts[4], &device) != nil || !deviceName.MatchString(device) || lp == 0 || rp == 0 || !local.IsValid() || !remote.IsValid() || local.Is4() != (name == "tcp_path4" || name == "udp_path4") || remote.Is4() != local.Is4() {
				return nil
			}
			key := pathKey{netip.AddrPortFrom(local, lp), netip.AddrPortFrom(remote, rp)}
			if udp {
				// A wildcard socket has no fixed source address. Keep all source-IP collisions ambiguous.
				key = udpKey(lp, key.remote)
				if !key.remote.IsValid() || !local.IsGlobalUnicast() || local.Zone() != "" || remote.Is4In6() || local.Is4In6() {
					continue
				}
			}
			// nft reports remaining seconds. Round age up, never backdate a new flow.
			sample := pathSample{device, before.Add(-time.Duration(9-*ttl) * time.Second)}
			if _, exists := paths[key]; exists || *ttl < 2 || (udp && *ttl < 7) || device == "lo" {
				sample = pathSample{}
			}
			paths[key] = sample
		}
	}
	return paths
}

func (s pathSample) after(start time.Time) string {
	if start.IsZero() || !s.oldest.After(start) {
		return ""
	}
	return s.device
}

func readPaths(ctx context.Context, name string) map[pathKey]pathSample {
	before := time.Now()
	cmd := exec.CommandContext(ctx, "/usr/sbin/nft", "-j", "-nn", "list", "set", "inet", "wellboard", name)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil
	}
	if cmd.Start() != nil {
		return nil
	}
	const limit = 512 << 10
	raw, err := io.ReadAll(io.LimitReader(stdout, limit+1))
	stdout.Close()
	if cmd.Wait() != nil || err != nil || len(raw) > limit || ctx.Err() != nil {
		return nil
	}
	return parsePaths(raw, name, before)
}

func (m *Manager) ConnectionEvents(ctx context.Context) []ConnectionEvent {
	return m.connectionEvents(ctx, readPaths)
}

func (m *Manager) connectionEvents(ctx context.Context, read func(context.Context, string) map[pathKey]pathSample) []ConnectionEvent {
	events := []ConnectionEvent{}
	udpOwners := make(map[pathKey]int)
	cache := make(map[string]map[pathKey]pathSample, 4)
	ctx, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
	defer cancel()
	m.Range(func(t Tracker) bool {
		info := t.Info()
		key := info.transport
		ambiguous := false
		if key.local.IsValid() && key.local.Addr().IsUnspecified() {
			if prior, exists := udpOwners[key]; exists {
				if prior >= 0 {
					events[prior].EgressInterface = ""
				}
				ambiguous = true
			}
			udpOwners[key] = -1
		}
		e, ok := info.Event(time.Now())
		if !ok {
			return true
		}
		if !ambiguous && (e.Protocol == "tcp" || e.Protocol == "udp") && key.local.IsValid() && key.remote.IsValid() {
			name := e.Protocol + "_path4"
			if key.local.Addr().Is6() {
				name = e.Protocol + "_path6"
			}
			paths, cached := cache[name]
			if !cached {
				paths = read(ctx, name)
				cache[name] = paths
			}
			if device := paths[key].after(info.Start); device != "" && ctx.Err() == nil && m.Get(e.ID) == t {
				e.EgressInterface = device
			}
		}
		if !ambiguous && e.Protocol == "udp" && key.local.IsValid() {
			udpOwners[key] = len(events)
		}
		events = append(events, e)
		return true
	})
	return events
}
