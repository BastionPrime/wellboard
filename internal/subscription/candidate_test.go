package subscription

import (
	"context"
	"encoding/json"
	"github.com/wellboard/wellboard/internal/model"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type independent struct{ err error }

func (i independent) Fetch(ctx context.Context, url, hw string, d DeviceInfo) ([]byte, ResponseHeaders, error) {
	if url == "second-secret" {
		return nil, ResponseHeaders{}, i.err
	}
	return []byte(yamlBody), ResponseHeaders{}, nil
}
func TestPrepareIsolation(t *testing.T) {
	st := testState()
	second := st.Sources[0]
	second.ID = "second"
	second.URL = "second-secret"
	st.Sources = append(st.Sources, second)
	st.Servers = []model.Server{{ID: "saved", SourceID: second.ID}}
	for _, e := range []error{ErrForbidden, ErrExpired, ErrRemoved, ErrRevoked} {
		u := Updater{Fetcher: independent{e}, HWID: "test", Device: &DeviceInfo{}}
		c, err := u.Prepare(context.Background(), st, "", true)
		if err != nil {
			t.Fatal(err)
		}
		if len(st.Servers) != 1 || st.Servers[0].Stale || c.Result.Servers["sub_1"] != 2 || c.State.Servers[0].Stale != (e != ErrForbidden) {
			t.Fatal(c.Result)
		}
		b, _ := json.Marshal(c)
		if strings.Contains(string(b), "secret") {
			t.Fatal("URL leaked")
		}
	}
}

func TestLegacyWire(t *testing.T) {
	const id = "1ED7CB8487C753AA95CE39D7685E8053"
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for k, v := range map[string]string{"User-Agent": "WellBoard/1.0.4 mihomo", "X-Hwid": id, "X-Device-OS": "OpenWrt", "X-Ver-OS": "24.10", "X-Device-Model": "Router"} {
			if r.Header.Get(k) != v {
				t.Error(k)
			}
		}
		if r.URL.RequestURI() != "/sub/mihomo?format=yaml" || r.Method != "GET" {
			t.Error("unexpected request")
		}
		w.Write([]byte(yamlBody))
	}))
	defer srv.Close()
	c := NewClient("1.0.4")
	c.HTTP = srv.Client()
	if _, _, e := c.Fetch(context.Background(), srv.URL+"/sub/mihomo?format=yaml", id, DeviceInfo{OS: "OpenWrt", OSVersion: "24.10", Model: "Router"}); e != nil {
		t.Fatal(e)
	}
}

func acceptTestCandidate(st *model.State) func(context.Context, *Candidate) error {
	return func(_ context.Context, c *Candidate) error { *st = *c.State; return nil }
}
func TestCoordinatorRequired(t *testing.T) {
	st := testState()
	store := &fakeStore{st}
	u := Updater{Store: store, Fetcher: independent{}, HWID: "test", Device: &DeviceInfo{}}
	if _, err := u.UpdateForced(context.Background()); err != ErrNoCoordinator || store.st != st || len(st.Servers) != 0 {
		t.Fatal("published without coordinator")
	}
	u.Submit = func(_ context.Context, c *Candidate) error {
		v := c.Versions["sub_1"]
		if v.Size != len(yamlBody) || len(v.SHA256) != 64 {
			t.Error("missing version")
		}
		return context.Canceled
	}
	if _, err := u.UpdateForced(context.Background()); err != context.Canceled || store.st != st || len(st.Servers) != 0 {
		t.Fatal("published rejected candidate")
	}
}

func TestChecksumRejectsBeforeMerge(t *testing.T) {
	st := testState()
	st.Servers = []model.Server{{ID: "saved", SourceID: "sub_1", Raw: map[string]any{"password": "secret"}}}
	u := Updater{Fetcher: independent{}, HWID: "test", Device: &DeviceInfo{}, ExpectedSHA256: map[string]string{"sub_1": strings.Repeat("0", 64)}}
	c, e := u.Prepare(context.Background(), st, "", true)
	if e != nil || c.Result.Errors["sub_1"] != ErrIntegrity.Error() || len(c.Versions) != 0 || len(c.Changes) != 0 || c.State.Servers[0].Stale {
		t.Fatal("checksum bypass")
	}
	c.State.Servers[0].Raw["password"] = "changed"
	if st.Servers[0].Raw["password"] != "secret" {
		t.Fatal("candidate aliases active state")
	}
}
