package oauth

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"golang.org/x/oauth2"
)

// ErrReadOnlyLogin is returned when the API refuses a change made with a read-only login.
var ErrReadOnlyLogin = errors.New("access denied: this login is read-only. Run \"rootly login\" again and select write permissions on the authorization page")

// NewHTTPClient creates an http.Client that uses stored OAuth tokens with auto-refresh.
// The userAgent is set on all requests. The base transport is used for underlying HTTP calls.
func NewHTTPClient(cfg *oauth2.Config, base http.RoundTripper, userAgent string) (*http.Client, error) {
	ts, err := tokenSourceFromStored(cfg)
	if err != nil {
		return nil, err
	}

	transport := &readOnlyTransport{
		base:   &oauth2.Transport{Source: ts, Base: base},
		source: ts,
	}

	// Wrap with user-agent transport
	return &http.Client{
		Transport: &userAgentTransport{
			base:      transport,
			userAgent: userAgent,
		},
	}, nil
}

// persistingTokenSource wraps a TokenSource and saves refreshed tokens to disk.
type persistingTokenSource struct {
	mu              sync.Mutex
	base            oauth2.TokenSource
	lastAccessToken string
	scope           string
}

func (p *persistingTokenSource) Token() (*oauth2.Token, error) {
	tok, err := p.base.Token()
	if err != nil {
		errMsg := err.Error()
		if strings.Contains(errMsg, "token") || strings.Contains(errMsg, "401") || strings.Contains(errMsg, "invalid_grant") {
			return nil, fmt.Errorf("session expired — run 'rootly login' to re-authenticate: %w", err)
		}
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if tok.AccessToken != p.lastAccessToken {
		p.lastAccessToken = tok.AccessToken
		data := TokenDataFromOAuth2(tok)
		// Refresh responses can omit scope when the grant is unchanged.
		if data.Scope == "" {
			data.Scope = p.scope
		}
		p.scope = data.Scope
		_ = SaveTokens(data)
	}
	return tok, nil
}

// readOnlyTransport explains why the API refused a change made with a read-only login.
// The API answers 404 instead of 403 when a token lacks the scope for a change.
type readOnlyTransport struct {
	base   http.RoundTripper
	source *persistingTokenSource
}

func (t *readOnlyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err != nil || req.Method == http.MethodGet || req.Method == http.MethodHead {
		return resp, err
	}
	if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusNotFound {
		return resp, nil
	}
	t.source.mu.Lock()
	scope := t.source.scope
	t.source.mu.Unlock()
	if !isReadOnlyScope(scope) {
		return resp, nil
	}
	_ = resp.Body.Close()
	return nil, ErrReadOnlyLogin
}

// userAgentTransport sets User-Agent on all requests.
type userAgentTransport struct {
	base      http.RoundTripper
	userAgent string
}

func (t *userAgentTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req2 := req.Clone(req.Context())
	if t.userAgent != "" {
		req2.Header.Set("User-Agent", t.userAgent)
	}
	return t.base.RoundTrip(req2)
}
