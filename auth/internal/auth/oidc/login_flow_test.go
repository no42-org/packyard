/*
 * Copyright 2026 Ronny Trommer <ronny@no42.org>
 * SPDX-License-Identifier: GPL-3.0-or-later
 */

package oidc

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/no42-org/packyard-auth/internal/auth"
	"github.com/no42-org/packyard-auth/internal/handler"
	"github.com/no42-org/packyard-auth/internal/middleware"
	"github.com/no42-org/packyard-auth/internal/store"
)

// startPackyard serves the login routes, wired as in cmd/server, with a real
// store and a real provider for iss. operator@example.org is allowlisted.
func startPackyard(t *testing.T, iss *testIssuer) (baseURL string, st *store.SQLiteStore) {
	t.Helper()
	st, err := store.NewSQLiteStore(filepath.Join(t.TempDir(), "auth.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.AllowlistOperator(context.Background(), "operator@example.org", store.OperatorRoleAdmin, "test"); err != nil {
		t.Fatalf("AllowlistOperator: %v", err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	st.SetAuditLogger(logger)
	h := handler.NewAuthHandler(st, st, logger)
	h.Operators = st
	h.Providers = map[string]auth.OAuthProvider{auth.ProviderOIDC: New(iss.config())}
	h.State = auth.NewMemStateStore(t.Context(), 0)

	r := chi.NewRouter()
	r.Get("/api/v1/auth/login/{provider}", h.Login)
	r.Get("/api/v1/auth/callback/{provider}", h.Callback)
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return srv.URL, st
}

// get requests target without following redirects and requires one. It returns
// the redirect target and the response cookies.
func get(t *testing.T, target string, cookies ...*http.Cookie) (*url.URL, []*http.Cookie) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, target, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		t.Fatalf("GET %s: %v", target, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("GET %s: status %d, want 302", target, resp.StatusCode)
	}
	location, err := resp.Location()
	if err != nil {
		t.Fatalf("GET %s: %v", target, err)
	}
	return location, resp.Cookies()
}

// signIn runs the login as a browser would and returns where the callback
// sends the browser and whether it set a session cookie. The issuer's own
// sign-in page is skipped: its test token endpoint accepts any code.
func signIn(t *testing.T, iss *testIssuer, baseURL string) (location string, hasSession bool) {
	t.Helper()
	// The handle cookie is Secure, so a cookie jar would not send it back over
	// plain HTTP. Carry it by hand.
	authorize, cookies := get(t, baseURL+"/api/v1/auth/login/oidc")

	callback := url.Values{"state": {authorize.Query().Get("state")}, "code": {"code"}}
	landing, cookies := get(t, baseURL+"/api/v1/auth/callback/oidc?"+callback.Encode(), cookies...)

	// The issuer must be able to match the verifier to the challenge.
	verifier, _ := iss.codeVerifier.Load().(string)
	if got, want := auth.PKCECodeChallenge(verifier), authorize.Query().Get("code_challenge"); got != want {
		t.Errorf("verifier sent to the issuer hashes to %q, want the challenge %q", got, want)
	}

	for _, c := range cookies {
		if c.Name == middleware.SessionCookieName && c.Value != "" {
			hasSession = true
		}
	}
	return landing.RequestURI(), hasSession
}

func TestLoginFlow_AllowlistedOperatorGetsSession(t *testing.T) {
	iss := newTestIssuer(t)
	iss.claims = map[string]any{
		"email":              "Operator@Example.org",
		"email_verified":     true,
		"preferred_username": "ronny",
	}
	baseURL, st := startPackyard(t, iss)

	location, hasSession := signIn(t, iss, baseURL)
	if location != "/admin/" {
		t.Errorf("redirected to %q, want /admin/", location)
	}
	if !hasSession {
		t.Error("no session cookie set")
	}
	op, err := st.GetOperatorByEmail(context.Background(), "operator@example.org")
	if err != nil {
		t.Fatalf("GetOperatorByEmail: %v", err)
	}
	if op.OIDCUsername != "ronny" || op.FirstSeenProvider != "oidc" {
		t.Errorf("operator has oidc_username=%q first_seen_provider=%q, want ronny and oidc",
			op.OIDCUsername, op.FirstSeenProvider)
	}
}

func TestLoginFlow_Rejected(t *testing.T) {
	tests := map[string]struct {
		claims map[string]any
		code   string
	}{
		"not on the allowlist": {
			claims: map[string]any{"email": "stranger@example.org", "email_verified": true},
			code:   "OPERATOR_NOT_ALLOWED",
		},
		"allowlisted but email not verified": {
			claims: map[string]any{"email": "operator@example.org", "email_verified": false},
			code:   "EMAIL_NOT_VERIFIED",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			iss := newTestIssuer(t)
			iss.claims = tc.claims
			baseURL, _ := startPackyard(t, iss)

			location, hasSession := signIn(t, iss, baseURL)
			if want := "/admin/login?error=" + tc.code; location != want {
				t.Errorf("redirected to %q, want %q", location, want)
			}
			if hasSession {
				t.Error("a session cookie was set")
			}
		})
	}
}
