package features

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/rootlyhq/rootly-cli/internal/api"
	"github.com/rootlyhq/rootly-cli/internal/config"
	"github.com/rootlyhq/rootly-cli/internal/fakeapi"
)

func TestRefresh(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	fake := &fakeapi.Server{Token: "token"}
	server := httptest.NewServer(fake)
	defer server.Close()
	client, err := api.NewClient(&config.Config{APIKey: "token", Endpoint: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	refresh := func(want bool, when string) {
		t.Helper()
		Refresh(context.Background(), client)
		if Enabled(ObservabilityLogs) != want {
			t.Errorf("%s: enabled is not %v", when, want)
		}
	}

	if Enabled(ObservabilityLogs) {
		t.Error("enabled before the first check")
	}
	fake.SetFlags(map[string]bool{ObservabilityLogs: true})
	refresh(true, "flag on")
	fake.SetFlags(map[string]bool{ObservabilityLogs: false})
	refresh(false, "flag off")

	fake.SetFlags(nil)
	refresh(true, "no flag, logs work")
	fake.Fail(503, "", "Down")
	refresh(true, "no flag, API down")
	fake.Fail(403, "observability_unavailable", "No")
	refresh(false, "no flag, logs refused")
	fake.Fail(0, "", "")
	refresh(true, "no flag, logs work again")
	fake.Token = "other"
	refresh(true, "login expired")

	Forget()
	if Enabled(ObservabilityLogs) {
		t.Error("still enabled after Forget")
	}
}
