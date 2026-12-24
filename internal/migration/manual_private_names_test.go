package migration

import (
	"testing"

	"github.com/wellboard/wellboard/internal/model"
)

func TestManualNamesSafe(t *testing.T) {
	const (
		password = "synthetic-password-one"
		token    = "synthetic-token-two"
		uuid     = "af000000-0000-4000-8000-000000000001"
		obfs     = "synthetic-obfs-two"
	)
	for _, tc := range []struct {
		name       string
		serverName string
		subName    string
		want       bool
	}{
		{name: "same public server name in separate feeds", want: true},
		{name: "own password", serverName: password},
		{name: "other server token", serverName: token},
		{name: "other server UUID", serverName: uuid},
		{name: "other server obfs password", serverName: obfs},
		{name: "other server password within name", serverName: "Before synthetic-password-two after"},
		{name: "other server password within subscription name", subName: "Before synthetic-password-two after"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			profile := model.Profile{Subscriptions: []model.Subscription{
				{ID: "feed-one", Name: "First feed"},
				{ID: "feed-two", Name: "Second feed"},
			}}
			servers := map[string][]model.Server{
				"feed-one": {{ID: "server-one", SourceID: "feed-one", Name: "Shared node", Type: "ss",
					Raw: map[string]any{"name": "Shared node", "password": password}}},
				"feed-two": {{ID: "server-two", SourceID: "feed-two", Name: "Shared node", Type: "ss",
					Raw: map[string]any{"name": "Shared node", "password": "synthetic-password-two", "token": token, "uuid": uuid, "obfs-password": obfs}}},
			}
			if tc.serverName != "" {
				servers["feed-one"][0].Name = tc.serverName
				servers["feed-one"][0].Raw["name"] = tc.serverName
			}
			if tc.subName != "" {
				profile.Subscriptions[0].Name = tc.subName
			}
			if got := manualNamesSafe(profile, servers); got != tc.want {
				t.Fatalf("manualNamesSafe returned %t; want %t", got, tc.want)
			}
		})
	}
}

func TestShortManualCredentials(t *testing.T) {
	profile := model.Profile{Subscriptions: []model.Subscription{{ID: "feed1", Name: "Automatic"}}}
	for _, password := range []string{"1", "a", "ru"} {
		servers := map[string][]model.Server{"feed1": {{Name: "Route RU1", Raw: map[string]any{"password": password}}}}
		if !manualNamesSafe(profile, servers) {
			t.Fatal("incidental short match")
		}
		servers["feed1"][0].Name = " " + password + " "
		if manualNamesSafe(profile, servers) {
			t.Fatal("accepted password as name")
		}
	}
}
