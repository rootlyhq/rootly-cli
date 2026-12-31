package auth

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/rootlyhq/rootly-cli/internal/fakeapi"
	"github.com/rootlyhq/rootly-cli/internal/features"
	"github.com/rootlyhq/rootly-cli/internal/oauth"
)

func TestFeaturesFollowTheLogin(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	fake := &fakeapi.Server{Token: "access"}
	fake.SetFlags(map[string]bool{features.ObservabilityLogs: true})
	server := httptest.NewServer(fake)
	defer server.Close()
	login := func(accessToken string) {
		t.Helper()
		if err := oauth.SaveTokens(&oauth.TokenData{AccessToken: accessToken, RefreshToken: "r", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
		refreshFeatures(context.Background(), server.URL)
	}

	login("access")
	if !features.Enabled(features.ObservabilityLogs) {
		t.Error("login did not find the feature")
	}
	login("another user")
	if features.Enabled(features.ObservabilityLogs) {
		t.Error("kept the features of the previous user")
	}
	login("access")
	if err := LogoutCmd.RunE(LogoutCmd, nil); err != nil {
		t.Fatal(err)
	}
	if features.Enabled(features.ObservabilityLogs) {
		t.Error("kept the features after a logout")
	}
}
