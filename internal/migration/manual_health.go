package migration

import (
	"encoding/json"

	"github.com/wellboard/wellboard/internal/generator"
)

func standardFallback(members []string, options map[string]any, servers map[string]map[string]any) bool {
	if len(members) < 2 || len(members) > 64 || options["url"] != generator.HealthCheckURL ||
		options["interval"] != 60 || options["timeout"] != 5000 || options["lazy"] != false {
		return false
	}
	for key := range options {
		switch key {
		case "hidden", "icon", "url", "interval", "timeout", "lazy":
		default:
			return false
		}
	}
	seen := make(map[string]bool, len(members))
	for _, member := range members {
		if member == "" || seen[member] || servers[member] == nil {
			return false
		}
		seen[member] = true
	}
	return true
}

func automaticFallback(fields map[string]json.RawMessage) bool {
	var url, expected string
	var fixed *string
	return json.Unmarshal(fields["fixed"], &fixed) == nil && fixed != nil && *fixed == "" &&
		json.Unmarshal(fields["testUrl"], &url) == nil && url == generator.HealthCheckURL &&
		json.Unmarshal(fields["expectedStatus"], &expected) == nil && expected == "*"
}
