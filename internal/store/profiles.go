package store

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	profileLimit = 8 << 20
	sourceLimit  = 80 << 20
)

var ErrQuota = errors.New("offline profile quota exceeded")

type Snapshot struct {
	ID                        string
	Revision                  uint64
	Schema                    int
	At                        time.Time
	Reason, Initiator, Digest string
	Sources                   map[string]string
}

// Journal and history share one rename, so there is no crash window between
// promoting a profile and clearing the outstanding rollback obligation.
type Journal struct {
	History                []Snapshot
	Transaction            string
	Pending                bool
	Result                 string
	CandidateID            string
	StartedAt, CompletedAt time.Time
	RollbackRevision       uint64 `json:",omitempty"`
	RollbackBase           uint64 `json:",omitempty"`
	Checksum               string `json:",omitempty"`
}

// Vault is owned by a single apply manager. Root must be a dedicated directory.
type Vault struct{ Root string }

func Digest(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

func durable(root, name string, data []byte) error {
	f, err := os.CreateTemp(root, ".stage-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	d, err := os.Open(root)
	if err != nil {
		return err
	}
	defer d.Close()
	if err = os.Rename(f.Name(), filepath.Join(root, name)); err != nil {
		return err
	}
	return d.Sync()
}

func (v Vault) Read() (Journal, error) {
	var j Journal
	b, err := os.ReadFile(filepath.Join(v.Root, "journal.json"))
	if err != nil {
		return j, err
	}
	if json.Unmarshal(b, &j) != nil || len(j.History) == 0 || len(j.History) > 6 || (j.Pending && j.Transaction == "") {
		return Journal{}, errors.New("invalid recovery journal")
	}
	if j.Checksum != "" {
		sum := j.Checksum
		j.Checksum = ""
		raw, _ := json.Marshal(j)
		if Digest(raw) != sum {
			return Journal{}, errors.New("journal checksum mismatch")
		}
	}
	if j.Pending && j.Result != "PREPARED" && j.Result != "APPLYING" || !j.Pending && j.Result != "COMMITTED" && j.Result != "ROLLED_BACK" {
		return Journal{}, errors.New("invalid journal phase")
	}
	return j, nil
}

func (v Vault) Write(j Journal) error {
	j.Checksum = ""
	raw, err := json.Marshal(j)
	if err != nil {
		return err
	}
	j.Checksum = Digest(raw)
	b, err := json.Marshal(j)
	if err != nil {
		return err
	}
	if len(b) > 1<<20 {
		return ErrQuota
	}
	return durable(v.Root, "journal.json", b)
}

func (v Vault) object(key string, limit int64, output io.Writer) (int64, error) {
	if len(key) != 64 || !filepath.IsLocal(key) || filepath.Base(key) != key {
		return 0, errors.New("invalid digest")
	}
	f, err := os.Open(filepath.Join(v.Root, key))
	if err != nil {
		return 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(output, h), io.LimitReader(f, limit+1))
	if err != nil {
		return 0, err
	}
	if n > limit {
		return 0, ErrQuota
	}
	if fmt.Sprintf("%x", h.Sum(nil)) != key {
		return 0, errors.New("offline object checksum mismatch")
	}
	return n, nil
}

// PinSource uses the same durable object format and quota as Stage.
func (v Vault) PinSource(data []byte) (string, error) {
 if len(data)>sourceLimit {return "",ErrQuota}
 if err:=os.MkdirAll(v.Root,dirMode);err!=nil {return "",err}
 key:=Digest(data)
 if _,err:=v.object(key,int64(len(data)),io.Discard);err==nil {return key,nil}
 if err:=durable(v.Root,key,data);err!=nil {return "",err}
 return key,nil
}

func (v Vault) Profile(s Snapshot) (json.RawMessage, error) {
	var data bytes.Buffer
	_, err := v.object(s.Digest, profileLimit, &data)
	if err != nil {
		return nil, err
	}
	return data.Bytes(), nil
}

// Check pins the previous working set as well as the candidate until commit.
func (v Vault) Check(history []Snapshot) error {
	profiles, sources := int64(profileLimit), int64(sourceLimit)
	seen := map[string]bool{}
	for _, s := range history {
		n, err := v.object(s.Digest, profiles, io.Discard)
		if err != nil {
			return err
		}
		profiles -= n
		for _, key := range s.Sources {
			if seen[key] {
				continue
			}
			seen[key] = true
			n, err = v.object(key, sources, io.Discard)
			if err != nil {
				return err
			}
			sources -= n
		}
	}
	return nil
}

func (v Vault) Stage(s Snapshot, profile json.RawMessage, blobs map[string][]byte, history []Snapshot) error {
	if err := os.MkdirAll(v.Root, dirMode); err != nil {
		return err
	}
	if s.Digest != Digest(profile) || !json.Valid(profile) {
		return errors.New("invalid profile")
	}
	if len(profile) > profileLimit {
		return ErrQuota
	}
	remaining := sourceLimit
	for key, data := range blobs {
		remaining -= len(data)
		if remaining < 0 {
			return ErrQuota
		}
		if key != Digest(data) {
			return errors.New("unexpected source digest")
		}
	}
	put := func(key string, data []byte) error {
		if _, err := v.object(key, int64(len(data)), io.Discard); err == nil {
			return nil
		}
		return durable(v.Root, key, data)
	}
	for _, key := range s.Sources {
		if b, ok := blobs[key]; ok {
			if err := put(key, b); err != nil {
				return err
			}
		}
	}
	if err := put(s.Digest, profile); err != nil {
		return err
	}
	return v.Check(append([]Snapshot{s}, history...))
}

func (v Vault) Collect(history []Snapshot) error {
	keep := map[string]bool{}
	for _, s := range history {
		keep[s.Digest] = true
		for _, key := range s.Sources {
			keep[key] = true
		}
	}
	items, err := os.ReadDir(v.Root)
	if err != nil {
		return err
	}
	for _, item := range items {
		name := item.Name()
		if keep[name] || item.IsDir() {
			continue
		}
		if _, e := hex.DecodeString(name); (len(name) == 64 && e == nil) || strings.HasPrefix(name, ".stage-") {
			if err = os.Remove(filepath.Join(v.Root, name)); err != nil {
				return err
			}
		}
	}
	return nil
}
