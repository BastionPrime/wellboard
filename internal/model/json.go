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
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	return d.Decode(dst) == nil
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
