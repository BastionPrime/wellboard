package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	c "github.com/wellboard/wellboard/internal/contracts"
	"github.com/wellboard/wellboard/internal/model"
	"io"
	"net"
	"time"
)

type Call struct {
	Session string `json:"ubus_rpc_session"`
	Method  string `json:"method"`
	Payload string `json:"payload"`
}

func ReadProfile(in io.Reader) (model.Profile, error) {
	var p model.Profile
	b, e := io.ReadAll(io.LimitReader(in, 524289))
	if e != nil || len(b) > 524288 || !model.StrictJSON(b, &p) {
		return model.Profile{}, errors.New("invalid profile")
	}
	return p, p.Validate()
}
func Run(args []string, in io.Reader, out io.Writer, socket string) int {
	fail := func(code string) int { json.NewEncoder(out).Encode(c.Reply{Error: &c.Fault{Code: code}}); return 1 }
	if len(args) == 0 || args[0] != "call" && len(args) != 1 {
		return fail("invalid")
	}
	methods := c.Methods()
	var method string
	switch args[0] {
	case "list":
		list := map[string]any{}
		for k := range methods {
			list[k] = map[string]string{"ubus_rpc_session": "", "payload": ""}
		}
		json.NewEncoder(out).Encode(list)
		return 0
	case "validate":
		p, e := ReadProfile(in)
		if e != nil {
			return fail("invalid")
		}
		fmt.Fprintf(out, "{\"revision\":%d}\n", p.Revision)
		return 0
	case "call":
		if len(args) != 2 {
			return fail("invalid")
		}
		method = args[1]
	case "transaction", "confirm", "abort", "diff", "cancel", "save", "get":
		method = "config." + args[0]
	case "export":
		method = "backup.export"
	case "diagnostics":
		method = "diagnostics.run"
	case "rollback":
		method = "config.rollback"
	case "restore":
		method = "backup.import"
	case "apply":
		method = "config.apply"
	case "task":
		method = "tasks.get"
	case "status":
		method = "status"
	default:
		return fail("unknown_method")
	}
	if _, ok := methods[method]; !ok {
		return fail("unknown_method")
	}
	var q Call
	b, e := io.ReadAll(io.LimitReader(in, 2<<20))
	if e != nil || len(b) >= 2<<20 || !model.StrictJSON(b, &q) || q.Method != "" {
		return fail("invalid")
	}
	q.Method = method
	if q.Payload == "" {
		q.Payload = "{}"
	}
	conn, e := net.DialTimeout("unix", socket, time.Second)
	if e != nil {
		return fail("unavailable")
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(6 * time.Second))
	if json.NewEncoder(conn).Encode(q) != nil {
		return fail("unavailable")
	}
	var reply json.RawMessage
	if json.NewDecoder(io.LimitReader(conn, 2<<20)).Decode(&reply) != nil {
		return fail("unavailable")
	}
	if method == "backup.export" {
		var envelope struct {
			Data  json.RawMessage `json:"data"`
			Error *c.Fault        `json:"error,omitempty"`
		}
		if !model.StrictJSON(reply, &envelope) {
			return fail("invalid")
		}
		if envelope.Error != nil {
			return fail(envelope.Error.Code)
		}
		if _, err := ReadProfile(bytes.NewReader(envelope.Data)); err != nil {
			return fail("invalid")
		}
	}
	json.NewEncoder(out).Encode(reply)
	if args[0] != "call" && bytes.Contains(reply, []byte(`"error":`)) {
		return 1
	}
	return 0
}
