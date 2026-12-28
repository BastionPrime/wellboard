package migration

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/wellboard/wellboard/internal/store"
	"gopkg.in/yaml.v3"
)

const selectorConfigPath = "/etc/nikki/run/config.yaml"

type selectorProcess struct {
	pid        int
	start      uint64
	dir, image os.FileInfo
}

func pinSelectorProcess(pid int) (*selectorProcess, error) {
	if pid <= 1 || os.Geteuid() != 0 {
		return nil, ErrNikkiRules104
	}
	base := "/proc/" + strconv.Itoa(pid)
	dir, err := os.Stat(base)
	if err != nil || dir.Sys().(*syscall.Stat_t).Uid != 0 {
		return nil, ErrNikkiRules104
	}
	image, err := os.Stat(base + "/exe")
	if err != nil || !image.Mode().IsRegular() || image.Sys().(*syscall.Stat_t).Uid != 0 || image.Mode().Perm()&0022 != 0 {
		return nil, ErrNikkiRules104
	}
	bin, err := os.Stat("/usr/bin/mihomo")
	if err != nil || !os.SameFile(image, bin) {
		return nil, ErrNikkiRules104
	}
	for _, suffix := range []string{"/root", "/ns/net", "/ns/mnt", "/ns/pid"} {
		a, err := os.Stat(base + suffix)
		b, e := os.Stat("/proc/self" + suffix)
		if err != nil || e != nil || !os.SameFile(a, b) {
			return nil, ErrNikkiRules104
		}
	}
	cmd, err := os.ReadFile(base + "/cmdline")
	if err != nil || !bytes.Equal(cmd, []byte("/usr/bin/mihomo\x00-d\x00/etc/nikki/run\x00")) {
		return nil, ErrNikkiRules104
	}
	stat, err := os.ReadFile(base + "/stat")
	end := bytes.LastIndexByte(stat, ')')
	if err != nil || end < 0 {
		return nil, ErrNikkiRules104
	}
	fields := bytes.Fields(stat[end+1:])
	if len(fields) < 20 {
		return nil, ErrNikkiRules104
	}
	start, err := strconv.ParseUint(string(fields[19]), 10, 64)
	after, e := os.Stat(base)
	if err != nil || start == 0 || e != nil || !os.SameFile(dir, after) {
		return nil, ErrNikkiRules104
	}
	return &selectorProcess{pid: pid, start: start, dir: dir, image: image}, nil
}

func (p *selectorProcess) valid() bool {
	cur, err := pinSelectorProcess(p.pid)
	return err == nil && cur.start == p.start && os.SameFile(cur.dir, p.dir) && os.SameFile(cur.image, p.image)
}

func (p *selectorProcess) ownsCache() bool {
	cache, err := os.Lstat("/etc/nikki/run/cache.db")
	if err != nil || !cache.Mode().IsRegular() || cache.Mode().Perm()&0022 != 0 || cache.Sys().(*syscall.Stat_t).Uid != 0 || cache.Sys().(*syscall.Stat_t).Nlink != 1 {
		return false
	}
	dir := "/proc/" + strconv.Itoa(p.pid) + "/fd"
	fds, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, fd := range fds {
		if st, e := os.Stat(filepath.Join(dir, fd.Name())); e == nil && os.SameFile(st, cache) {
			return true
		}
	}
	return false
}

// Linux prints each 32-bit address word in native byte order, including
// IPv4-mapped addresses accepted on a dual-stack listener.
func procSelectorAddr(raw string) (netip.AddrPort, bool) {
	host, port, ok := strings.Cut(raw, ":")
	if !ok || (len(host) != 8 && len(host) != 32) || len(port) != 4 {
		return netip.AddrPort{}, false
	}
	var b [16]byte
	for i := 0; i < len(host); i += 8 {
		x, err := strconv.ParseUint(host[i:i+8], 16, 32)
		if err != nil {
			return netip.AddrPort{}, false
		}
		binary.NativeEndian.PutUint32(b[i/2:], uint32(x))
	}
	a, _ := netip.AddrFromSlice(b[:len(host)/2])
	v, err := strconv.ParseUint(port, 16, 16)
	return netip.AddrPortFrom(a.Unmap(), uint16(v)), err == nil
}

func selectorPeerInode(local, remote netip.AddrPort) (string, error) {
	var inode string
	for _, path := range []string{"/proc/self/net/tcp", "/proc/self/net/tcp6"} {
		f, err := os.Open(path)
		if errors.Is(err, os.ErrNotExist) && strings.HasSuffix(path, "tcp6") {
			continue
		}
		if err != nil {
			return "", ErrNikkiRules104
		}
		scan := bufio.NewScanner(f)
		for scan.Scan() {
			fields := strings.Fields(scan.Text())
			if len(fields) < 10 || fields[3] != "01" {
				continue
			}
			a, ok := procSelectorAddr(fields[1])
			if !ok || a != local {
				continue
			}
			b, ok := procSelectorAddr(fields[2])
			if !ok || b != remote {
				continue
			}
			if inode != "" || fields[7] != "0" {
				f.Close()
				return "", ErrNikkiRules104
			}
			if fields[9] != "0" {
				inode = fields[9]
			}
		}
		if f.Close() != nil || scan.Err() != nil {
			return "", ErrNikkiRules104
		}
	}
	return inode, nil
}

func ownsSelectorSocket(pid int, inode string) bool {
	if inode == "" || inode == "0" {
		return false
	}
	dir := "/proc/" + strconv.Itoa(pid) + "/fd"
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if link, err := os.Readlink(filepath.Join(dir, entry.Name())); err == nil && link == "socket:["+inode+"]" {
			return true
		}
	}
	return false
}

func (p *selectorProcess) confirmPeer(ctx context.Context, conn net.Conn) bool {
	if !p.valid() {
		return false
	}
	local := conn.LocalAddr().(*net.TCPAddr).AddrPort()
	remote := conn.RemoteAddr().(*net.TCPAddr).AddrPort()
	for i := 0; i < 8; i++ {
		inode, err := selectorPeerInode(remote, local)
		if err != nil {
			return false
		}
		if inode != "" {
			return ownsSelectorSocket(p.pid, inode) && p.valid() && ctx.Err() == nil
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(12 * time.Millisecond):
		}
	}
	return false
}

func selectorEndpoint(endpoint string) (netip.AddrPort, bool) {
	host, port, err := net.SplitHostPort(endpoint)
	n, e := strconv.ParseUint(port, 10, 16)
	if err != nil || e != nil || n == 0 || strconv.Itoa(int(n)) != port {
		return netip.AddrPort{}, false
	}
	if host == "" || host == "localhost" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || ip.Zone() != "" || ip.Is4In6() {
		return netip.AddrPort{}, false
	}
	if !ip.IsLoopback() {
		if !ip.IsPrivate() {
			return netip.AddrPort{}, false
		}
		addresses, err := net.InterfaceAddrs()
		if err != nil {
			return netip.AddrPort{}, false
		}
		found := false
		for _, a := range addresses {
			if prefix, err := netip.ParsePrefix(a.String()); err == nil && prefix.Addr() == ip {
				found = true
				break
			}
		}
		if !found {
			return netip.AddrPort{}, false
		}
	}
	return netip.AddrPortFrom(ip, uint16(n)), true
}

type selectorController struct {
	Endpoint string `yaml:"external-controller"`
	Secret   string `yaml:"secret"`
	Profile  struct {
		Store *bool `yaml:"store-selected"`
	} `yaml:"profile"`
}

func selectorSettings(digest string) (selectorController, error) {
	var cfg selectorController
	raw, err := runtimeRules104(selectorConfigPath)
	defer clear(raw)
	if err != nil || store.Digest(raw) != digest || yaml.Unmarshal(raw, &cfg) != nil {
		return selectorController{}, ErrNikkiRules104
	}
	return cfg, nil
}

func readSelectorGroups(ctx context.Context, addr netip.AddrPort, token string, verify func(context.Context, net.Conn) bool) ([]byte, string) {
	if verify == nil || token == "" || len(token) > 4096 || strings.ContainsAny(token, "\r\n\x00") {
		return nil, "selector_auth"
	}
	d := net.Dialer{Timeout: 2 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", addr.String())
	if err != nil {
		return nil, "selector_connect"
	}
	defer conn.Close()
	end, ok := ctx.Deadline()
	if !ok || conn.SetDeadline(end) != nil || !verify(ctx, conn) {
		return nil, "selector_peer"
	}
	// Use the very same verified connection for the challenge and the read.
	// No DNS, environment proxy, redirect, alternate destination or retry.
	reader := bufio.NewReader(conn)
	for _, authenticated := range []bool{false, true} {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr.String()+"/group", nil)
		if err != nil {
			return nil, "selector_request"
		}
		if authenticated {
			if !verify(ctx, conn) {
				return nil, "selector_peer"
			}
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if req.Write(conn) != nil {
			return nil, "selector_request"
		}
		resp, err := http.ReadResponse(reader, req)
		if err != nil {
			return nil, "selector_http"
		}
		limit := int64(4096)
		if authenticated {
			limit = 4 << 20
		}
		if resp.Close || resp.ContentLength > limit || resp.Header.Get("Content-Encoding") != "" || (!authenticated && resp.StatusCode != http.StatusUnauthorized) || (authenticated && resp.StatusCode != http.StatusOK) {
			conn.Close()
			resp.Body.Close()
			return nil, "selector_auth_response"
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		if err != nil || int64(len(data)) > limit {
			clear(data)
			conn.Close()
			resp.Body.Close()
			return nil, "selector_response"
		}
		if resp.Body.Close() != nil || reader.Buffered() != 0 || ctx.Err() != nil {
			clear(data)
			return nil, "selector_response"
		}
		if authenticated {
			if !verify(ctx, conn) {
				clear(data)
				return nil, "selector_peer_changed"
			}
			return data, ""
		}
		clear(data)
	}
	return nil, "selector_response"
}

// Decode only exact keys. Mihomo also sends unrelated fields such as delay
// histories, including mixed-case names and null values.
func selectorFields(data []byte) (map[string]json.RawMessage, bool) {
	d := json.NewDecoder(bytes.NewReader(data))
	t, err := d.Token()
	if err != nil || t != json.Delim('{') {
		return nil, false
	}
	out := make(map[string]json.RawMessage)
	for d.More() {
		k, err := d.Token()
		s, ok := k.(string)
		if err != nil || !ok || out[s] != nil || len(out) >= 128 {
			return nil, false
		}
		var value json.RawMessage
		if d.Decode(&value) != nil {
			return nil, false
		}
		out[s] = value
	}
	t, err = d.Token()
	return out, err == nil && t == json.Delim('}') && d.Decode(new(any)) == io.EOF
}

func decodeSelectorGroups(raw []byte, names []string) ([]nikkiSelector104, error) {
	if len(raw) > 4<<20 || !utf8.Valid(raw) || len(names) == 0 || len(names) > 512 {
		return nil, ErrNikkiRules104
	}
	outer, ok := selectorFields(raw)
	var rows []json.RawMessage
	if !ok || json.Unmarshal(outer["proxies"], &rows) != nil || len(rows) == 0 || len(rows) > 4096 {
		return nil, ErrNikkiRules104
	}
	wanted := make(map[string]bool, len(names))
	for _, name := range names {
		if name == "" || wanted[name] {
			return nil, ErrNikkiRules104
		}
		wanted[name] = true
	}
	byName := map[string]nikkiSelector104{}
	for _, raw := range rows {
		fields, ok := selectorFields(raw)
		var entry nikkiSelector104
		if !ok || json.Unmarshal(fields["name"], &entry.name) != nil || entry.name == "" {
			return nil, ErrNikkiRules104
		}
		if !wanted[entry.name] {
			continue
		}
		if _, dup := byName[entry.name]; dup || json.Unmarshal(fields["type"], &entry.kind) != nil || json.Unmarshal(fields["now"], &entry.now) != nil || entry.now == "" || json.Unmarshal(fields["all"], &entry.all) != nil || len(entry.all) == 0 || len(entry.all) > 4096 {
			return nil, ErrNikkiRules104
		}
		if v, ok := fields["udp"]; ok {
			var udp *bool
			if json.Unmarshal(v, &udp) != nil || udp == nil {
				return nil, ErrNikkiRules104
			}
			entry.udpKnown, entry.udp = true, *udp
		}
		switch entry.kind {
		case "Selector":
		case "Fallback":
			if !automaticFallback(fields) {
				return nil, ErrNikkiRules104
			}
			entry.automatic = true
		default:
			return nil, ErrNikkiRules104
		}
		members := make(map[string]bool, len(entry.all))
		for _, s := range entry.all {
			if s == "" || members[s] {
				return nil, ErrNikkiRules104
			}
			members[s] = true
		}
		if !members[entry.now] {
			return nil, ErrNikkiRules104
		}
		byName[entry.name] = entry
	}
	result := make([]nikkiSelector104, 0, len(names))
	for _, name := range names {
		entry, ok := byName[name]
		if !ok {
			return nil, ErrNikkiRules104
		}
		result = append(result, entry)
	}
	return result, nil
}
