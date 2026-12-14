package subscription

import (
	"context"
	"encoding/json"
	"github.com/wellboard/wellboard/internal/model"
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
