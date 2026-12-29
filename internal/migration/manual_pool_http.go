package migration

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/textproto"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

func validPoolMember(name string) bool {
	return name != "" && len(name) <= 1024 && utf8.ValidString(name) && strings.IndexFunc(name, unicode.IsControl) < 0
}

func validPoolSelectionName(name string) bool {
	return validPoolMember(name) && name != "." && name != ".." && !strings.ContainsAny(name, "/\\%")
}

func changePoolSelection(ctx context.Context, addr netip.AddrPort, token string, verify func(context.Context, net.Conn) bool, group, restore string, allow func([]byte) bool) (attempted, acknowledged bool) {
	end, ok := ctx.Deadline()
	if !ok || verify == nil || allow == nil || token == "" || len(token) > 4096 || strings.ContainsAny(token, "\r\n\x00") ||
		!validPoolSelectionName(group) || (restore != "" && !validPoolMember(restore)) {
		return false, false
	}
	base := "http://" + addr.String()
	method := http.MethodDelete
	var payload io.Reader
	if restore != "" {
		method = http.MethodPut
		data, err := json.Marshal(map[string]string{"name": restore})
		if err != nil {
			return false, false
		}
		defer clear(data)
		payload = bytes.NewReader(data)
	}
	change, err := http.NewRequestWithContext(ctx, method, base+"/proxies/"+url.PathEscape(group), payload)
	if err != nil {
		return false, false
	}
	if payload != nil {
		change.Header.Set("Content-Type", "application/json")
	}
	change.Header.Set("Authorization", "Bearer "+token)

	d := net.Dialer{Timeout: 2 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", addr.String())
	if err != nil {
		return false, false
	}
	defer conn.Close()
	peer := func() bool { return ctx.Err() == nil && verify(ctx, conn) && ctx.Err() == nil }
	if conn.SetDeadline(end) != nil || !peer() {
		return false, false
	}
	// readSelectorGroups closes its socket. Keep both reads and the change on this one.
	reader := bufio.NewReader(conn)
	for _, authenticated := range []bool{false, true} {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/group", nil)
		if err != nil {
			return false, false
		}
		limit, status := int64(4096), http.StatusUnauthorized
		if authenticated {
			if !peer() {
				return false, false
			}
			req.Header.Set("Authorization", "Bearer "+token)
			limit, status = 4<<20, http.StatusOK
		}
		if req.Write(conn) != nil {
			return false, false
		}
		resp, err := http.ReadResponse(reader, req)
		if err != nil || resp.Close || resp.ContentLength > limit || resp.Header.Get("Content-Encoding") != "" || resp.StatusCode != status {
			return false, false
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		if err != nil || int64(len(body)) > limit || resp.Body.Close() != nil || reader.Buffered() != 0 || ctx.Err() != nil {
			clear(body)
			return false, false
		}
		if authenticated {
			accepted := peer() && allow(body)
			clear(body)
			if !accepted || !peer() {
				return false, false
			}
		} else {
			clear(body)
		}
	}
	attempted = true
	if change.Write(conn) != nil || !poolSelectionNoContent(reader, change) {
		return true, false
	}
	return true, peer()
}

func poolSelectionNoContent(reader *bufio.Reader, req *http.Request) bool {
	// ReadResponse normalizes the body length of a 204 to zero. Check the
	// original framing too, including a declared body sent in a later packet.
	var header bytes.Buffer
	for {
		line, err := reader.ReadSlice('\n')
		if err != nil || !bytes.HasSuffix(line, []byte("\r\n")) || header.Len()+len(line) > 4096 {
			return false
		}
		header.Write(line)
		if len(line) == 2 {
			break
		}
	}
	raw := header.Bytes()
	fields := textproto.NewReader(bufio.NewReader(bytes.NewReader(raw)))
	if _, err := fields.ReadLine(); err != nil {
		return false
	}
	h, err := fields.ReadMIMEHeader()
	if err != nil || len(h.Values("Transfer-Encoding")) != 0 || len(h.Values("Trailer")) != 0 {
		return false
	}
	length := h.Values("Content-Length")
	resp, err := http.ReadResponse(bufio.NewReader(&header), req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.Proto == "HTTP/1.1" && resp.StatusCode == http.StatusNoContent && !resp.Close &&
		resp.ContentLength == 0 && len(resp.TransferEncoding) == 0 && len(resp.Trailer) == 0 &&
		(len(length) == 0 || len(length) == 1 && length[0] == "0") &&
		len(resp.Header.Values("Content-Encoding")) == 0 && reader.Buffered() == 0
}
