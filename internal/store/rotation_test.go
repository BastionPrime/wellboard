package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/wellboard/wellboard/internal/model"
)

func TestRetireSourcesFailClosed(t *testing.T) {
	for _, mode := range []string{"pending", "wrong_transaction", "checksum", "no_checksum", "damaged_profile", "invalid_header", "symlink", "legacy"} {
		t.Run(mode, func(t *testing.T) {
			v := newProxyVault(t)
			ref, err := v.PutProxySource([]byte(`{"test":"old"}`))
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(proxiesDir(v), ref)
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			batch, err := v.BeginURLs("p")
			must(err)
			link, err := batch.Put("https://source.invalid/feed")
			must(err)
			must(batch.Commit())
			snapshot := func(n uint64) Snapshot {
				t.Helper()
				profile := model.Profile{ID: "p", SchemaVersion: 1, Revision: n, DefaultAction: model.RouteAction{Kind: "DIRECT"}}
				if n == 1 {
					profile.Subscriptions = []model.Subscription{{ID: "s", Name: "source", Enabled: true, URLRef: link}}
					server := model.ProfileServer{ID: "a", Name: "A", Type: "vless", SubscriptionID: "s", SecretRef: ref}
					if mode == "legacy" {
						server.SubscriptionID = ""
					}
					profile.Servers = []model.ProfileServer{server}
				}
				b, err := json.Marshal(profile)
				must(err)
				s := Snapshot{ID: "p", Schema: 1, Revision: n, Digest: Digest(b)}
				must(v.Stage(s, b, nil, nil))
				return s
			}
			old := snapshot(1)
			j := Journal{Transaction: "tx", CandidateID: "p", Result: "COMMITTED"}
			for n := 7; n > 1; n-- {
				j.History = append(j.History, snapshot(uint64(n)))
			}
			switch mode {
			case "pending":
				j.Pending = true
				j.Result = "APPLYING"
			case "wrong_transaction":
				j.Transaction = "other"
			case "invalid_header":
				j.History[3].ID = "other"
			case "damaged_profile":
				must(os.WriteFile(filepath.Join(v.Root, j.History[0].Digest), []byte(`{}`), 0600))
			case "symlink":
				must(os.Rename(path, path+".original"))
				must(os.Symlink(path+".original", path))
			}
			must(v.Write(j))
			if mode == "checksum" || mode == "no_checksum" {
				if mode == "checksum" {
					j.Checksum = "broken"
				}
				b, e := json.Marshal(j)
				must(e)
				must(durable(v.Root, "journal.json", b))
			}
			err = v.RetireSources(old, "tx")
			if mode != "legacy" && err == nil {
				t.Fatal("ambiguity ignored")
			}
			if mode != "legacy" {
				must(v.WithURL("p", link, func(string) error { return nil }))
			}
			if _, err := os.Lstat(path); err != nil {
				t.Fatal("private file removed")
			}
		})
	}
}
