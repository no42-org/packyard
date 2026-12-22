/*
 * Copyright 2026 Ronny Trommer <ronny@no42.org>
 * SPDX-License-Identifier: GPL-3.0-or-later
 */

package oidc

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"

	"github.com/no42-org/packyard-auth/internal/auth"
)

const (
	testClientID    = "client"
	testRedirectURI = "https://admin.example/api/v1/auth/callback/oidc"
	testKeyID       = "test-key"
)

// testIssuer is an OpenID Connect issuer on a loopback HTTP server. Set
// the configuration fields before the provider makes its first request.
type testIssuer struct {
	t   *testing.T
	url string
	key *rsa.PrivateKey // published in the JWKS

	signingKey        *rsa.PrivateKey // signs ID tokens; defaults to key
	claims            map[string]any  // claims of the ID token the token endpoint returns
	omitIDToken       bool
	discoveryFailures int64         // number of initial discovery requests to answer with 503
	discoveryOmit     string        // field to leave out of the discovery document
	discoveryGate     chan struct{} // when set, discovery does not answer until it is closed

	discoveryRequests atomic.Int64
	codeVerifier      atomic.Value // string, as last received by the token endpoint
}

func newTestIssuer(t *testing.T) *testIssuer {
	t.Helper()
	key := newRSAKey(t)
	iss := &testIssuer{t: t, key: key, signingKey: key}

	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		n := iss.discoveryRequests.Add(1)
		if iss.discoveryGate != nil {
			select {
			case <-iss.discoveryGate:
			case <-r.Context().Done(): // the client gave up
				return
			}
		}
		if n <= iss.discoveryFailures {
			http.Error(w, "starting up", http.StatusServiceUnavailable)
			return
		}
		doc := map[string]any{
			"issuer":                                iss.url,
			"authorization_endpoint":                iss.url + "/authorize",
			"token_endpoint":                        iss.url + "/token",
			"jwks_uri":                              iss.url + "/jwks",
			"id_token_signing_alg_values_supported": []string{"RS256"},
		}
		delete(doc, iss.discoveryOmit)
		iss.writeJSON(w, doc)
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, _ *http.Request) {
		iss.writeJSON(w, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{
			{Key: iss.key.Public(), KeyID: testKeyID, Algorithm: string(jose.RS256), Use: "sig"},
		}})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		iss.codeVerifier.Store(r.PostFormValue("code_verifier"))
		body := map[string]any{"access_token": "atk", "token_type": "Bearer"}
		if !iss.omitIDToken {
			body["id_token"] = iss.issueToken(iss.claims)
		}
		iss.writeJSON(w, body)
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	iss.url = srv.URL
	return iss
}

func newRSAKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	return key
}

func (i *testIssuer) writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		i.t.Errorf("write response: %v", err)
	}
}

// issueToken returns a signed ID token with the given claims. iss, aud, exp
// and sub get values the provider accepts unless claims sets them.
func (i *testIssuer) issueToken(claims map[string]any) string {
	all := map[string]any{
		"iss": i.url,
		"aud": testClientID,
		"exp": time.Now().Add(time.Hour).Unix(),
		"sub": "subject-1",
	}
	for k, v := range claims {
		all[k] = v
	}
	payload, err := json.Marshal(all)
	if err != nil {
		i.t.Errorf("marshal claims: %v", err)
		return ""
	}
	signer, err := jose.NewSigner(jose.SigningKey{
		Algorithm: jose.RS256,
		Key:       jose.JSONWebKey{Key: i.signingKey, KeyID: testKeyID},
	}, nil)
	if err != nil {
		i.t.Errorf("new signer: %v", err)
		return ""
	}
	jws, err := signer.Sign(payload)
	if err != nil {
		i.t.Errorf("sign token: %v", err)
		return ""
	}
	token, err := jws.CompactSerialize()
	if err != nil {
		i.t.Errorf("serialize token: %v", err)
	}
	return token
}

func (i *testIssuer) config() Config {
	return Config{
		Issuer:       i.url,
		ClientID:     testClientID,
		ClientSecret: "secret",
		RedirectURI:  testRedirectURI,
	}
}

func (i *testIssuer) exchange() (*auth.OAuthIdentity, error) {
	return New(i.config()).Exchange(context.Background(), "code", "verifier")
}

// assertRejected checks the sentinel and that the message names the expected
// cause. Without the cause, a test would also pass on an unrelated failure
// such as a broken test issuer.
func assertRejected(t *testing.T, err, sentinel error, cause string) {
	t.Helper()
	if !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want %v", err, sentinel)
	}
	if !strings.Contains(err.Error(), cause) {
		t.Errorf("err = %q, want it to mention %q", err, cause)
	}
}

// assertDiscoveryFailed checks that a login start reports err as a discovery
// failure with the expected cause, and not as a failed token exchange.
func assertDiscoveryFailed(t *testing.T, err error, cause string) {
	t.Helper()
	if err == nil {
		t.Fatal("err = nil, want a discovery failure")
	}
	if errors.Is(err, auth.ErrTokenExchange) {
		t.Errorf("err = %q, must not be a token exchange failure", err)
	}
	for _, want := range []string{"discovery failed", cause} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %q, want it to mention %q", err, want)
		}
	}
}

func TestExchange_ValidToken(t *testing.T) {
	iss := newTestIssuer(t)
	iss.claims = map[string]any{
		"email":              "Ronny@Example.org",
		"email_verified":     true,
		"preferred_username": "ronny",
	}

	got, err := New(iss.config()).Exchange(context.Background(), "code", "the-verifier")
	if err != nil {
		t.Fatalf("Exchange: %v", err)
	}
	want := auth.OAuthIdentity{
		Email:          "ronny@example.org",
		OrgMember:      true,
		ProviderUserID: "ronny",
		Provider:       "oidc",
	}
	if *got != want {
		t.Errorf("identity = %+v, want %+v", *got, want)
	}
	if v := iss.codeVerifier.Load(); v != "the-verifier" {
		t.Errorf("issuer received code_verifier %v, want the-verifier", v)
	}
}

func TestExchange_NoPreferredUsername_UsesSub(t *testing.T) {
	iss := newTestIssuer(t)
	iss.claims = map[string]any{"email": "a@example.org", "email_verified": true, "sub": "abc-123"}

	got, err := iss.exchange()
	if err != nil {
		t.Fatalf("Exchange: %v", err)
	}
	if got.ProviderUserID != "abc-123" {
		t.Errorf("ProviderUserID = %q, want abc-123", got.ProviderUserID)
	}
}

func TestExchange_BadSignature(t *testing.T) {
	iss := newTestIssuer(t)
	iss.signingKey = newRSAKey(t)
	iss.claims = map[string]any{"email": "a@example.org", "email_verified": true}

	_, err := iss.exchange()
	assertRejected(t, err, auth.ErrTokenExchange, "signature")
}

func TestExchange_WrongAudience(t *testing.T) {
	iss := newTestIssuer(t)
	iss.claims = map[string]any{"email": "a@example.org", "email_verified": true, "aud": "other-client"}

	_, err := iss.exchange()
	assertRejected(t, err, auth.ErrTokenExchange, "other-client")
}

func TestExchange_WrongIssuer(t *testing.T) {
	iss := newTestIssuer(t)
	iss.claims = map[string]any{"email": "a@example.org", "email_verified": true, "iss": "https://evil.example"}

	_, err := iss.exchange()
	assertRejected(t, err, auth.ErrTokenExchange, "https://evil.example")
}

func TestExchange_Expired(t *testing.T) {
	iss := newTestIssuer(t)
	iss.claims = map[string]any{
		"email":          "a@example.org",
		"email_verified": true,
		"exp":            time.Now().Add(-time.Hour).Unix(),
	}

	_, err := iss.exchange()
	assertRejected(t, err, auth.ErrTokenExchange, "expired")
}

func TestExchange_MissingIDToken(t *testing.T) {
	iss := newTestIssuer(t)
	iss.omitIDToken = true

	_, err := iss.exchange()
	assertRejected(t, err, auth.ErrTokenExchange, "id_token")
}

func TestExchange_EmailNotVerified(t *testing.T) {
	tests := map[string]map[string]any{
		"claim absent": {"email": "a@example.org"},
		"false":        {"email": "a@example.org", "email_verified": false},
		"string true":  {"email": "a@example.org", "email_verified": "true"},
	}
	for name, claims := range tests {
		t.Run(name, func(t *testing.T) {
			iss := newTestIssuer(t)
			iss.claims = claims
			if _, err := iss.exchange(); !errors.Is(err, auth.ErrUnverifiedEmail) {
				t.Errorf("err = %v, want ErrUnverifiedEmail", err)
			}
		})
	}
}

func TestExchange_NoEmail(t *testing.T) {
	iss := newTestIssuer(t)
	iss.claims = map[string]any{"email_verified": true}

	if _, err := iss.exchange(); !errors.Is(err, auth.ErrNoEmail) {
		t.Errorf("err = %v, want ErrNoEmail", err)
	}
}

// pathRecorder forwards requests and counts them by URL path.
type pathRecorder struct {
	mu    sync.Mutex
	paths map[string]int
}

func (p *pathRecorder) RoundTrip(req *http.Request) (*http.Response, error) {
	p.mu.Lock()
	p.paths[req.URL.Path]++
	p.mu.Unlock()
	return http.DefaultTransport.RoundTrip(req)
}

func TestExchange_UsesConfiguredHTTPClient(t *testing.T) {
	iss := newTestIssuer(t)
	iss.claims = map[string]any{"email": "a@example.org", "email_verified": true}
	rec := &pathRecorder{paths: map[string]int{}}
	cfg := iss.config()
	cfg.HTTPClient = &http.Client{Transport: rec}

	if _, err := New(cfg).Exchange(context.Background(), "code", "verifier"); err != nil {
		t.Fatalf("Exchange: %v", err)
	}
	for _, path := range []string{"/.well-known/openid-configuration", "/token", "/jwks"} {
		if rec.paths[path] != 1 {
			t.Errorf("configured client saw %d requests to %s, want 1", rec.paths[path], path)
		}
	}
}

func TestAuthorizeURL_Params(t *testing.T) {
	iss := newTestIssuer(t)

	got, err := New(iss.config()).AuthorizeURL(context.Background(), "the-state", "the-challenge")
	if err != nil {
		t.Fatalf("AuthorizeURL: %v", err)
	}
	if !strings.HasPrefix(got, iss.url+"/authorize?") {
		t.Errorf("URL = %q, want the issuer's authorization endpoint", got)
	}
	u, err := url.Parse(got)
	if err != nil {
		t.Fatalf("parse URL: %v", err)
	}
	want := map[string]string{
		"client_id":             testClientID,
		"redirect_uri":          testRedirectURI,
		"response_type":         "code",
		"scope":                 "openid email profile",
		"state":                 "the-state",
		"code_challenge":        "the-challenge",
		"code_challenge_method": "S256",
	}
	for k, v := range want {
		if g := u.Query().Get(k); g != v {
			t.Errorf("%s = %q, want %q", k, g, v)
		}
	}
}

func TestAuthorizeURL_DiscoveryFailsThenRecovers(t *testing.T) {
	iss := newTestIssuer(t)
	iss.discoveryFailures = 1
	p := New(iss.config())

	_, err := p.AuthorizeURL(context.Background(), "s", "c")
	assertDiscoveryFailed(t, err, "503")

	got, err := p.AuthorizeURL(context.Background(), "s", "c")
	if err != nil {
		t.Fatalf("second AuthorizeURL: %v", err)
	}
	if got == "" {
		t.Error("second AuthorizeURL returned an empty URL")
	}
}

func TestAuthorizeURL_ConcurrentFirstLoginsDiscoverOnce(t *testing.T) {
	iss := newTestIssuer(t)
	p := New(iss.config())

	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if _, err := p.AuthorizeURL(context.Background(), "s", "c"); err != nil {
				t.Errorf("AuthorizeURL: %v", err)
			}
		})
	}
	wg.Wait()
	if n := iss.discoveryRequests.Load(); n != 1 {
		t.Errorf("discovery requests = %d, want 1", n)
	}
}

func TestAuthorizeURL_StalledIssuerFailsAllWaitersTogether(t *testing.T) {
	const timeout = 500 * time.Millisecond
	iss := newTestIssuer(t)
	iss.discoveryGate = make(chan struct{}) // never closed
	cfg := iss.config()
	cfg.HTTPClient = &http.Client{Timeout: timeout}
	p := New(cfg)

	start := time.Now()
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if _, err := p.AuthorizeURL(context.Background(), "s", "c"); err == nil || !strings.Contains(err.Error(), "discovery failed") {
				t.Errorf("err = %v, want a discovery failure", err)
			}
		})
	}
	wg.Wait()
	if elapsed := time.Since(start); elapsed >= 2*timeout {
		t.Errorf("10 callers took %v, want about one client timeout (%v)", elapsed, timeout)
	}
	if n := iss.discoveryRequests.Load(); n != 1 {
		t.Errorf("discovery requests = %d, want 1 shared attempt", n)
	}
}

func TestDiscovery_CancelledCallerLeavesSharedAttemptRunning(t *testing.T) {
	tests := map[string]struct {
		call        func(*Provider, context.Context) error
		assertError func(t *testing.T, err error, cause string)
	}{
		"AuthorizeURL": {
			call: func(p *Provider, ctx context.Context) error {
				_, err := p.AuthorizeURL(ctx, "s", "c")
				return err
			},
			assertError: assertDiscoveryFailed,
		},
		"Exchange": {
			call: func(p *Provider, ctx context.Context) error {
				_, err := p.Exchange(ctx, "code", "verifier")
				return err
			},
			assertError: func(t *testing.T, err error, cause string) {
				t.Helper()
				assertRejected(t, err, auth.ErrTokenExchange, "discovery failed: "+cause)
			},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			iss := newTestIssuer(t)
			iss.discoveryGate = make(chan struct{})
			p := New(iss.config())

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			result := make(chan error, 1)
			go func() { result <- tc.call(p, ctx) }()
			for deadline := time.Now().Add(5 * time.Second); iss.discoveryRequests.Load() == 0; {
				if time.Now().After(deadline) {
					t.Fatal("discovery never started")
				}
				time.Sleep(time.Millisecond)
			}

			cancel()
			select {
			case err := <-result:
				tc.assertError(t, err, context.Canceled.Error())
			case <-time.After(2 * time.Second): // well below the 10 second client timeout
				t.Fatal("cancelled caller kept waiting for discovery")
			}

			// The next caller gets the result of the attempt already running.
			close(iss.discoveryGate)
			if _, err := p.AuthorizeURL(context.Background(), "s", "c"); err != nil {
				t.Fatalf("AuthorizeURL after the issuer answered: %v", err)
			}
			if n := iss.discoveryRequests.Load(); n != 1 {
				t.Errorf("discovery requests = %d, want 1", n)
			}
		})
	}
}

func TestAuthorizeURL_IncompleteDiscoveryDocument(t *testing.T) {
	for _, field := range []string{"authorization_endpoint", "token_endpoint", "jwks_uri"} {
		t.Run(field, func(t *testing.T) {
			iss := newTestIssuer(t)
			iss.discoveryOmit = field
			p := New(iss.config())

			for range 2 {
				_, err := p.AuthorizeURL(context.Background(), "s", "c")
				assertDiscoveryFailed(t, err, field)
			}
			if n := iss.discoveryRequests.Load(); n != 2 {
				t.Errorf("discovery requests = %d, want 2: the failure must not be cached", n)
			}
		})
	}
}

func TestNew_DoesNotContactIssuer(t *testing.T) {
	iss := newTestIssuer(t)
	New(iss.config())
	if n := iss.discoveryRequests.Load(); n != 0 {
		t.Errorf("New made %d discovery requests, want 0", n)
	}
}

func TestLabel(t *testing.T) {
	for name, want := range map[string]string{"": "OIDC", "Pocket ID": "Pocket ID"} {
		if got := New(Config{Name: name}).Label(); got != want {
			t.Errorf("Label with Name %q = %q, want %q", name, got, want)
		}
	}
}
