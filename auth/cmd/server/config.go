/*
 * Copyright 2026 Ronny Trommer <ronny@no42.org>
 * SPDX-License-Identifier: GPL-3.0-or-later
 */

package main

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"time"
)

// envDuration reads a Go duration from the environment variable key.
//
// Unset or empty returns def. The value must parse with time.ParseDuration,
// so a bare number such as "30" is rejected: operators must write "30s".
// Negative values and values above max are rejected. Zero is allowed so a
// caller can use it to mean "disabled".
func envDuration(key string, def, max time.Duration) (time.Duration, error) {
	raw, ok := os.LookupEnv(key)
	if !ok || raw == "" {
		return def, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("%s=%q is not a valid duration; use Go duration syntax such as \"30s\" or \"1m\"", key, raw)
	}
	if d < 0 {
		return 0, fmt.Errorf("%s=%q must not be negative", key, raw)
	}
	if d > max {
		return 0, fmt.Errorf("%s=%q exceeds the maximum of %s", key, raw, max)
	}
	return d, nil
}

// validOIDCIssuer reports whether issuer is an absolute URL that is safe to
// trust for operator login: https, or http on a loopback host.
//
// Over plain HTTP, someone on the network path can replace the discovery
// document and the signing keys, and so forge a login for any allowlisted
// operator. Loopback traffic never leaves the machine, so an identity provider
// running locally can be used for testing.
func validOIDCIssuer(issuer string) bool {
	u, err := url.Parse(issuer)
	if err != nil {
		return false
	}
	host := u.Hostname()
	switch u.Scheme {
	case "https":
		return host != ""
	case "http":
		return strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()
	default:
		return false
	}
}
