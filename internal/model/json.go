package model

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// StrictJSON applies the same wire restrictions to RPC, disk and CLI inputs.
func StrictJSON(raw []byte, dst any) bool {
	if !utf8.Valid(raw) || !json.Valid(raw) || !validJSON(json.NewDecoder(bytes.NewReader(raw)), 0) {
		return false
	}
	return decodeFields(raw, dst) == nil
}

func decodeFields(raw []byte, dst any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	return d.Decode(dst)
}

func validJSON(d *json.Decoder, depth int) bool {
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
			if k != strings.ToLower(k) {
				return false
			}
			if e != nil || !ok || seen[k] || !validJSON(d, depth+1) {
				return false
			}
			seen[k] = true
		}
		_, e = d.Token()
	case json.Delim('['):
		for d.More() {
			if !validJSON(d, depth+1) {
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
	return decodeRequired(raw, (*wire)(v), "id", "name", "priority", "enabled", "device_ids", "device_group_ids", "service_ids", "action", "failure")
}

func (v *Subscription) UnmarshalJSON(raw []byte) error {
	type wire Subscription
	return decodeRequired(raw, (*wire)(v), "enabled")
}

func (v *ProfileServer) UnmarshalJSON(raw []byte) error {
	type wire ProfileServer
	return decodeRequired(raw, (*wire)(v), "disabled")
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
