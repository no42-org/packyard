/*
 * Copyright 2026 Ronny Trommer <ronny@no42.org>
 * SPDX-License-Identifier: GPL-3.0-or-later
 */

// Package oidc implements login through any OpenID Connect issuer that
// supports discovery, such as Pocket ID, Keycloak or Authentik.
//
// The ID token's signature is verified against the issuer's published keys,
// together with its issuer, audience and expiry. The Microsoft provider skips
// the signature because it only ever talks to one well-known authority. Here
// the operator supplies the issuer, so the provider cannot assume anything
// about the endpoint that returns the token.
//
// The issuer decides who may log in to this client. There is no separate
// organisation check: a verified token is the membership signal.
//
// The provider sends no nonce. It relies on the issuer enforcing PKCE to bind
// the code to the browser that started the login. An issuer that ignores
// code_challenge is not supported.
package oidc

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	gooidc "github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
	"golang.org/x/sync/singleflight"

	"github.com/no42-org/packyard-auth/internal/auth"
)

// Config describes one client registration at an issuer.
type Config struct {
	Issuer       string // exactly as the issuer's discovery document states it
	ClientID     string
	ClientSecret string
	RedirectURI  string
	Name         string       // button label; defaults to "OIDC"
	HTTPClient   *http.Client // defaults to a 10 second timeout
}

// Provider satisfies auth.OAuthProvider for a generic OpenID Connect issuer.
// It is safe for concurrent use.
type Provider struct {
	cfg Config

	discovery singleflight.Group           // shares one attempt between concurrent logins
	client    atomic.Pointer[issuerClient] // nil until discovery has succeeded
}

// issuerClient holds what discovery yields: where to send the browser and the
// code, and how to verify the tokens that come back.
type issuerClient struct {
	oauth    oauth2.Config
	verifier *gooidc.IDTokenVerifier
}

// New returns a provider. It does not contact the issuer. The first login
// does, so an issuer that is down does not stop the server from starting.
func New(cfg Config) *Provider {
	if cfg.Name == "" {
		cfg.Name = "OIDC"
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: 10 * time.Second}
	}
	return &Provider{cfg: cfg}
}

func (p *Provider) Name() string  { return auth.ProviderOIDC }
func (p *Provider) Label() string { return p.cfg.Name }

func (p *Provider) AuthorizeURL(ctx context.Context, state, codeChallenge string) (string, error) {
	client, err := p.discover(ctx)
	if err != nil {
		return "", fmt.Errorf("oidc: %w", err)
	}
	// oauth2.S256ChallengeOption would hash its argument, but the caller
	// already passes the finished challenge.
	return client.oauth.AuthCodeURL(state,
		oauth2.SetAuthURLParam("code_challenge", codeChallenge),
		oauth2.SetAuthURLParam("code_challenge_method", "S256")), nil
}

func (p *Provider) Exchange(ctx context.Context, code, codeVerifier string) (*auth.OAuthIdentity, error) {
	client, err := p.discover(ctx)
	if err != nil {
		return nil, fmt.Errorf("oidc: %w", err)
	}
	claims, err := p.redeemCode(ctx, client, code, codeVerifier)
	if err != nil {
		return nil, fmt.Errorf("oidc: %w: %v", auth.ErrTokenExchange, err)
	}

	if claims.Email == "" {
		return nil, fmt.Errorf("oidc: %w", auth.ErrNoEmail)
	}
	if claims.EmailVerified != true {
		return nil, fmt.Errorf("oidc: %w", auth.ErrUnverifiedEmail)
	}

	userID := claims.PreferredUsername
	if userID == "" {
		userID = claims.Subject
	}
	return &auth.OAuthIdentity{
		Email:          strings.ToLower(claims.Email),
		OrgMember:      true, // see the package comment
		ProviderUserID: userID,
		Provider:       auth.ProviderOIDC,
	}, nil
}

// idTokenClaims holds the claims read from a verified ID token.
type idTokenClaims struct {
	Subject           string `json:"sub"`
	Email             string `json:"email"`
	PreferredUsername string `json:"preferred_username"`
	// Some issuers send the string "true". Decoding into any keeps that
	// distinct from the boolean, so it is rejected as unverified instead of
	// failing the whole exchange.
	EmailVerified any `json:"email_verified"`
}

// redeemCode trades the authorisation code for an ID token and returns its
// claims once the token has been verified.
func (p *Provider) redeemCode(ctx context.Context, client *issuerClient, code, codeVerifier string) (*idTokenClaims, error) {
	// Without this, oauth2 falls back to http.DefaultClient, which has no
	// timeout, and a stalled token endpoint would hang the login.
	ctx = gooidc.ClientContext(ctx, p.cfg.HTTPClient)
	token, err := client.oauth.Exchange(ctx, code, oauth2.VerifierOption(codeVerifier))
	if err != nil {
		return nil, err
	}
	rawIDToken, ok := token.Extra("id_token").(string)
	if !ok {
		return nil, errors.New("token response has no id_token")
	}
	// No nonce to check, see the package comment.
	idToken, err := client.verifier.Verify(ctx, rawIDToken)
	if err != nil {
		return nil, err
	}
	var claims idTokenClaims
	if err := idToken.Claims(&claims); err != nil {
		return nil, fmt.Errorf("decode id_token claims: %w", err)
	}
	return &claims, nil
}

// discover returns the client for the configured issuer. The first successful
// attempt is kept for the life of the provider. A failure is not remembered,
// so the next login tries again. Concurrent callers share one attempt, and
// each stops waiting when its own ctx ends.
func (p *Provider) discover(ctx context.Context) (*issuerClient, error) {
	if client := p.client.Load(); client != nil {
		return client, nil
	}
	attempt := p.discovery.DoChan("", func() (any, error) {
		// Another attempt may have succeeded since the check above.
		if client := p.client.Load(); client != nil {
			return client, nil
		}
		client, err := p.fetchIssuerClient()
		if err != nil {
			return nil, err
		}
		p.client.Store(client)
		return client, nil
	})
	select {
	case <-ctx.Done():
		return nil, fmt.Errorf("%w: discovery: %v", auth.ErrTokenExchange, ctx.Err())
	case result := <-attempt:
		if result.Err != nil {
			return nil, fmt.Errorf("%w: discovery: %v", auth.ErrTokenExchange, result.Err)
		}
		return result.Val.(*issuerClient), nil
	}
}

// fetchIssuerClient builds a client from the issuer's discovery document. It
// takes no context because its result serves every waiting login, so no single
// request may cancel it. The HTTP client's timeout bounds the call. The
// library reuses the same HTTP client for later key refreshes.
func (p *Provider) fetchIssuerClient() (*issuerClient, error) {
	ctx := gooidc.ClientContext(context.Background(), p.cfg.HTTPClient)
	provider, err := gooidc.NewProvider(ctx, p.cfg.Issuer)
	if err != nil {
		return nil, err
	}

	// The library accepts a document without these fields. Keeping such a
	// result would break every login until a restart.
	var doc struct {
		JWKSURL string `json:"jwks_uri"`
	}
	if err := provider.Claims(&doc); err != nil {
		return nil, err
	}
	endpoint := provider.Endpoint()
	switch {
	case endpoint.AuthURL == "":
		return nil, errors.New("document has no authorization_endpoint")
	case endpoint.TokenURL == "":
		return nil, errors.New("document has no token_endpoint")
	case doc.JWKSURL == "":
		return nil, errors.New("document has no jwks_uri")
	}

	return &issuerClient{
		oauth: oauth2.Config{
			ClientID:     p.cfg.ClientID,
			ClientSecret: p.cfg.ClientSecret,
			Endpoint:     endpoint,
			RedirectURL:  p.cfg.RedirectURI,
			Scopes:       []string{gooidc.ScopeOpenID, gooidc.ScopeEmail, gooidc.ScopeProfile},
		},
		verifier: provider.Verifier(&gooidc.Config{ClientID: p.cfg.ClientID}),
	}, nil
}
