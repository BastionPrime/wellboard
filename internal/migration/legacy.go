// Package migration stages a legacy import without writing live state or
// regenerating the identity. The original bundle is for protected export only.
package migration

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/wellboard/wellboard/internal/backup"
	"github.com/wellboard/wellboard/internal/hwid"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
)

type Staged struct {
	State    model.State   `json:"-"`
	Identity hwid.Identity `json:"-"`
	Original backup.Bundle `json:"-"`
	Review   []string      `json:"review"`
}

func Import104(state, identity []byte, templates map[string][]byte) (Staged, error) {
	var s Staged
	fields := strings.Fields(string(identity))
	if len(fields) != 2 || !hwid.ValidPattern.MatchString(fields[0]) || len(fields[1]) != 64 {
		return s, errors.New("invalid legacy identity")
	}
	if _, e := hex.DecodeString(fields[1]); e != nil {
		return s, errors.New("invalid legacy salt")
	}
	if len(state) > 8<<20 || json.Unmarshal(state, &s.State) != nil || s.State.Version != store.CurrentVersion {
		return Staged{}, errors.New("invalid v1.0.4 state")
	}
	s.Identity = hwid.Identity{HWID: fields[0], Salt: fields[1]}
	s.Original = backup.Bundle{Schema: s.State.Version, Product: "1.0.4", Created: time.Now().UTC(), Entities: bytes.Clone(state), Secrets: map[string][]byte{"identity": bytes.Clone(identity)}}
	for id, data := range templates {
		s.Original.Secrets["template:"+id] = bytes.Clone(data)
	}
	dec := json.NewDecoder(bytes.NewReader(state))
	dec.DisallowUnknownFields()
	if dec.Decode(new(model.State)) != nil {
		s.Review = append(s.Review, "unknown fields retained in protected original")
	}
	s.Review = append(s.Review, "validate default policy and individual settings against target schema")
	for _, route := range s.State.Routes {
		s.Review = append(s.Review, "check route conditions and failure policy: "+route.ID)
	}
	if len(templates) > 0 {
		s.Review = append(s.Review, "import custom templates separately")
	}
	return s, nil
}
