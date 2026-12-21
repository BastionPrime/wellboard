package subscription

import (
	"encoding/json"
	"maps"
	"strconv"
	"strings"

	"github.com/wellboard/wellboard/internal/convert"
	"github.com/wellboard/wellboard/internal/model"
)

func ProxySource(server model.Server) ([]byte, error) {
	if !model.ValidID(server.ID) || !model.ManagedProtocol(server.Type) {
		return nil, model.ErrProfile
	}
	raw := maps.Clone(server.Raw)
	if raw == nil || raw["type"] != server.Type || strings.Contains(server.Name, "://") {
		return nil, model.ErrProfile
	}
	for _, key := range []string{"dialer-proxy", "routing-mark", "interface-name", "certificate", "private-key"} {
		if _, found := raw[key]; found {
			return nil, model.ErrProfile
		}
	}
	port, e := strconv.ParseUint(Key(raw).Port, 10, 16)
	if e != nil || port == 0 {
		return nil, model.ErrProfile
	}
	raw["name"] = server.ID
	raw["port"] = port
	if server.Type == "vmess" {
		if aid, ok := raw["alterId"]; ok {
			if _, ambiguous := raw["alterid"]; ambiguous {
				return nil, model.ErrProfile
			}
			raw["alterid"] = aid
			delete(raw, "alterId")
		}
	}
	if convert.Validate(raw) != nil {
		return nil, model.ErrProfile
	}
	data, e := json.Marshal(raw)
	var decoded map[string]any
	if e != nil || !model.StrictJSON(data, &decoded) {
		return nil, model.ErrProfile
	}
	return data, nil
}
