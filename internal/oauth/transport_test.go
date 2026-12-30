package oauth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

func TestNewHTTPClient_SetsAuthAndUserAgent(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("USERPROFILE", tmpDir)

	tokens := &TokenData{
		AccessToken:  "my-token",
		RefreshToken: "my-refresh",
		ExpiresAt:    time.Now().Add(1 * time.Hour),
		TokenType:    "Bearer",
	}
	if err := SaveTokens(tokens); err != nil {
		t.Fatal(err)
	}

	var gotAuth, gotUA string
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotUA = r.Header.Get("User-Agent")
		w.WriteHeader(200)
	}))
	defer backend.Close()

	cfg := &oauth2.Config{
		ClientID: "test",
		Endpoint: oauth2.Endpoint{
			TokenURL:  backend.URL + "/oauth/token",
			AuthStyle: oauth2.AuthStyleInParams,
		},
	}

	client, err := NewHTTPClient(cfg, http.DefaultTransport, "rootly-cli/test")
	if err != nil {
		t.Fatalf("NewHTTPClient: %v", err)
	}

	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, backend.URL+"/test", http.NoBody)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	resp.Body.Close()

	if gotAuth != "Bearer my-token" {
		t.Errorf("Authorization = %q, want %q", gotAuth, "Bearer my-token")
	}
	if gotUA != "rootly-cli/test" {
		t.Errorf("User-Agent = %q, want %q", gotUA, "rootly-cli/test")
	}
}

func TestNewHTTPClient_NoTokens(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("USERPROFILE", tmpDir)

	cfg := &oauth2.Config{
		ClientID: "test",
		Endpoint: oauth2.Endpoint{TokenURL: "http://localhost/token"},
	}

	_, err := NewHTTPClient(cfg, http.DefaultTransport, "")
	if err == nil {
		t.Error("expected error when no tokens exist")
	}
}

func TestNewHTTPClient_RefreshesExpiredToken(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("USERPROFILE", tmpDir)

	// Token server for refresh
	tokenServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"access_token":  "fresh-token",
			"refresh_token": "fresh-refresh",
			"expires_in":    3600,
			"token_type":    "Bearer",
		})
	}))
	defer tokenServer.Close()

	// Save expired tokens
	tokens := &TokenData{
		AccessToken:  "expired-token",
		RefreshToken: "valid-refresh",
		Scope:        "ir.incidents:read",
		ExpiresAt:    time.Now().Add(-1 * time.Hour),
		TokenType:    "Bearer",
	}
	SaveTokens(tokens)

	cfg := &oauth2.Config{
		ClientID: "test",
		Endpoint: oauth2.Endpoint{
			TokenURL:  tokenServer.URL,
			AuthStyle: oauth2.AuthStyleInParams,
		},
	}

	client, err := NewHTTPClient(cfg, http.DefaultTransport, "")
	if err != nil {
		t.Fatalf("NewHTTPClient: %v", err)
	}

	var gotAuth string
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(200)
	}))
	defer backend.Close()

	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, backend.URL+"/test", http.NoBody)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	resp.Body.Close()

	if gotAuth != "Bearer fresh-token" {
		t.Errorf("Authorization = %q, want %q", gotAuth, "Bearer fresh-token")
	}

	// Verify refreshed tokens were persisted
	saved, _ := LoadTokens()
	if saved.Scope != tokens.Scope {
		t.Errorf("scope after refresh = %q, want %q", saved.Scope, tokens.Scope)
	}
	if saved.AccessToken != "fresh-token" {
		t.Errorf("saved AccessToken = %q", saved.AccessToken)
	}
}

func TestNewHTTPClient_UsesScopeReturnedByRefresh(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if err := SaveTokens(&TokenData{
		AccessToken:  "expired",
		RefreshToken: "refresh",
		ExpiresAt:    time.Now().Add(-time.Hour),
		Scope:        "ir.incidents:write",
	}); err != nil {
		t.Fatal(err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/token" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"fresh","token_type":"Bearer","scope":"ir.incidents:read"}`))
			return
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	defer server.Close()

	cfg := &oauth2.Config{Endpoint: oauth2.Endpoint{TokenURL: server.URL + "/token"}}
	client, err := NewHTTPClient(cfg, http.DefaultTransport, "")
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPatch, server.URL, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if resp != nil {
		_ = resp.Body.Close()
	}
	if !errors.Is(err, ErrReadOnlyLogin) {
		t.Fatalf("expected read-only error after refresh, got %v", err)
	}
	saved, err := LoadTokens()
	if err != nil {
		t.Fatal(err)
	}
	if saved.Scope != "ir.incidents:read" {
		t.Errorf("unexpected refreshed scope %q", saved.Scope)
	}
}

func TestNewHTTPClient_RefreshFailsSuggestsLogin(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("USERPROFILE", tmpDir)

	// Token server rejects refresh with invalid_grant
	tokenServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"error":"invalid_grant","error_description":"refresh token revoked"}`))
	}))
	defer tokenServer.Close()

	// Save expired tokens so refresh is triggered
	tokens := &TokenData{
		AccessToken:  "expired-token",
		RefreshToken: "revoked-refresh",
		ExpiresAt:    time.Now().Add(-1 * time.Hour),
		TokenType:    "Bearer",
	}
	SaveTokens(tokens)

	cfg := &oauth2.Config{
		ClientID: "test",
		Endpoint: oauth2.Endpoint{
			TokenURL:  tokenServer.URL,
			AuthStyle: oauth2.AuthStyleInParams,
		},
	}

	client, err := NewHTTPClient(cfg, http.DefaultTransport, "")
	if err != nil {
		t.Fatalf("NewHTTPClient: %v", err)
	}

	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, tokenServer.URL+"/test", http.NoBody)
	resp, err := client.Do(req)
	if resp != nil {
		resp.Body.Close()
	}
	if err == nil {
		t.Fatal("expected error when refresh token is revoked")
	}
	if !strings.Contains(err.Error(), "rootly login") {
		t.Errorf("error should suggest 'rootly login', got: %v", err)
	}
}

func TestNewHTTPClient_ExplainsWritesRefusedByReadOnlyLogin(t *testing.T) {
	tests := []struct {
		name   string
		scope  string
		method string
		status int
		want   bool
	}{
		{"read-only write hidden as not found", "openid ir.incidents:read", http.MethodPatch, http.StatusNotFound, true},
		{"read-only write forbidden", "openid ir.incidents:read", http.MethodPost, http.StatusForbidden, true},
		{"read-only write accepted", "openid ir.incidents:read", http.MethodPost, http.StatusOK, false},
		{"read-only read not found", "openid ir.incidents:read", http.MethodGet, http.StatusNotFound, false},
		{"write login not found", "openid ir.incidents:write", http.MethodPatch, http.StatusNotFound, false},
		{"login saved before scopes were stored", "", http.MethodPatch, http.StatusNotFound, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			tok := (&oauth2.Token{AccessToken: "a", TokenType: "Bearer", Expiry: time.Now().Add(time.Hour)}).
				WithExtra(map[string]any{"scope": tt.scope})
			if err := SaveOAuth2Token(tok); err != nil {
				t.Fatal(err)
			}
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.status)
			}))
			defer backend.Close()

			for attempt := 1; attempt <= 2; attempt++ {
				client, err := NewHTTPClient(&oauth2.Config{ClientID: "test"}, http.DefaultTransport, "test")
				if err != nil {
					t.Fatal(err)
				}
				req, err := http.NewRequestWithContext(context.Background(), tt.method, backend.URL, http.NoBody)
				if err != nil {
					t.Fatal(err)
				}
				resp, err := client.Do(req)
				if resp != nil {
					_ = resp.Body.Close()
				}
				if got := errors.Is(err, ErrReadOnlyLogin); got != tt.want {
					t.Errorf("attempt %d: read-only error = %v, want %v (err: %v)", attempt, got, tt.want, err)
				}
				if !tt.want && err != nil {
					t.Errorf("attempt %d: unexpected error: %v", attempt, err)
				}
			}
		})
	}
}
