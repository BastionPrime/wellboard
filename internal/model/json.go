package model

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// StrictJSON applies the same wire restrictions to RPC, disk and CLI inputs.
func StrictJSON(raw []byte, dst any) bool {
	return strictJSON(raw, dst, false)
}

// ProcdJSON allows case-sensitive environment names only in service.instances.name.env.
func ProcdJSON(raw []byte, dst any) bool { return strictJSON(raw, dst, true) }

func strictJSON(raw []byte, dst any, procd bool) bool {
	if !utf8.Valid(raw) || !json.Valid(raw) || !validJSON(json.NewDecoder(bytes.NewReader(raw)), 0, procd, false) {
		return false
	}
	return decodeFields(raw, dst) == nil
}

func decodeFields(raw []byte, dst any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	return d.Decode(dst)
}

func validJSON(d *json.Decoder, depth int, procd, env bool) bool {
	if depth > 16 {
		return false
	}
	tok, e := d.Token()
	if e != nil || tok == nil {
		return false
	}
	switch tok {
	case json.Delim('{'):
		seen := map[string]bool{}
		for d.More() {
			key, e := d.Token()
			k, ok := key.(string)
			if !env && k != strings.ToLower(k) {
				return false
			}
			if e != nil || !ok || seen[k] || !validJSON(d, depth+1, procd && (depth != 1 || k == "instances"), procd && depth == 3 && k == "env") {
				return false
			}
			seen[k] = true
		}
		_, e = d.Token()
	case json.Delim('['):
		for d.More() {
			if !validJSON(d, depth+1, false, false) {
				return false
			}
		}
		_, e = d.Token()
	}
	return e == nil
}

// Check presence before decoding into fields where false and zero are valid.
func decodeRequired(raw []byte, dst any, keys ...string) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	for _, key := range keys {
		if fields[key] == nil || string(fields[key]) == "null" {
			return ErrProfile
		}
	}
	return decodeFields(raw, dst)
}

func (v *Rule) UnmarshalJSON(raw []byte) error {
	type wire Rule
	var w struct {
		wire
		ActionChoices json.RawMessage `json:"action_choices"`
	}
	if err := decodeRequired(raw, &w, "id", "name", "priority", "enabled", "device_ids", "device_group_ids", "service_ids", "action", "failure"); err != nil {
		return err
	}
	if w.ActionChoices != nil && (json.Unmarshal(w.ActionChoices, &w.wire.ActionChoices) != nil || len(w.wire.ActionChoices) == 0) {
		return ErrProfile
	}
	*v = Rule(w.wire)
	return nil
}

func (v *Subscription) UnmarshalJSON(raw []byte) error {
	type wire Subscription
	return decodeRequired(raw, (*wire)(v), "enabled")
}

func (v *ProfileServer) UnmarshalJSON(raw []byte) error {
	type wire ProfileServer
	var w struct {
		wire
		Tags json.RawMessage `json:"tags"`
	}
	if err := decodeRequired(raw, &w, "disabled"); err != nil {
		return err
	}
	if w.Tags != nil && (json.Unmarshal(w.Tags, &w.wire.Tags) != nil || w.wire.Tags == nil) {
		return ErrProfile
	}
	*v = ProfileServer(w.wire)
	return nil
}

func (v *ServerGroup) UnmarshalJSON(raw []byte) error {
	type wire ServerGroup
	var w struct {
		wire
		SelectedID     json.RawMessage `json:"selected_id"`
		HealthCheck    json.RawMessage `json:"health_check"`
		SubscriptionID json.RawMessage `json:"subscription_id"`
		Tag            json.RawMessage `json:"tag"`
	}
	if err := decodeFields(raw, &w); err != nil {
		return err
	}
	if w.SelectedID != nil && (json.Unmarshal(w.SelectedID, &w.wire.SelectedID) != nil || !ValidID(w.wire.SelectedID)) {
		return ErrProfile
	}
	if w.SubscriptionID != nil && (json.Unmarshal(w.SubscriptionID, &w.wire.SubscriptionID) != nil || !ValidID(w.wire.SubscriptionID)) {
		return ErrProfile
	}
	if w.Tag != nil && (json.Unmarshal(w.Tag, &w.wire.Tag) != nil || !validTag(w.wire.Tag)) {
		return ErrProfile
	}
	if w.HealthCheck != nil && (!StrictJSON(w.HealthCheck, &w.wire.HealthCheck) || !validHealthCheck(w.wire.HealthCheck)) {
		return ErrProfile
	}
	*v = ServerGroup(w.wire)
	return nil
}

func (v *WanBinding) UnmarshalJSON(raw []byte) error {
	type wire WanBinding
	return decodeRequired(raw, (*wire)(v), "strict")
}

func (a *RouteAction) UnmarshalJSON(raw []byte) error {
	var w struct {
		Kind     string          `json:"kind"`
		TargetID json.RawMessage `json:"target_id"`
	}
	if err := decodeFields(raw, &w); err != nil {
		return err
	}
	switch w.Kind {
	case "DIRECT", "BLOCK", "BYPASS":
		if w.TargetID != nil {
			return ErrProfile
		}
		*a = RouteAction{Kind: w.Kind}
	case "SERVER", "GROUP", "GEO_AUTO", "MESH":
		var id string
		if json.Unmarshal(w.TargetID, &id) != nil || !ValidID(id) {
			return ErrProfile
		}
		*a = RouteAction{Kind: w.Kind, TargetID: id}
	default:
		return ErrProfile
	}
	return nil
}

func (f *FailurePolicy) UnmarshalJSON(raw []byte) error {
	type wire FailurePolicy
	var w wire
	if err := decodeFields(raw, &w); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	if w.Kind == "FALLBACK" {
		if (fields["target_id"] != nil) == (fields["targets"] != nil) {
			return ErrProfile
		}
	} else if fields["target_id"] != nil || fields["targets"] != nil || fields["final"] != nil {
		return ErrProfile
	}
	*f = FailurePolicy(w)
	return nil
}
