/*
 * Copyright 2026 Ronny Trommer <ronny@no42.org>
 * SPDX-License-Identifier: GPL-3.0-or-later
 */

import { useQuery } from "@tanstack/react-query";
import { useSearchParams } from "react-router-dom";

import { fetchLoginProviders, loginHref } from "../api/providers";

// Known error codes the OAuth callback may pass back via ?error=. Anything
// not in this set is rendered as a generic message so an attacker who
// crafts a `?error=PLEASE_CONTACT_supportscam@example.com` link cannot put
// arbitrary text on the login page. React already escapes children, but
// the social-engineering surface is real.
const KNOWN_ERROR_MESSAGES: Record<string, string> = {
  OPERATOR_NOT_ALLOWED: "Your email is not in the operator allowlist. Ask an admin to add you.",
  OPERATOR_DISABLED: "Your operator account is disabled. Ask an admin to re-enable it.",
  ORG_MEMBERSHIP_REQUIRED: "Your account is not in the organisation or tenant this Packyard allows.",
  EMAIL_NOT_VERIFIED: "The identity provider did not confirm your email address. Verify it there and retry.",
  INVALID_OAUTH_STATE: "OAuth state mismatch. Retry the login.",
  OAUTH_EXCHANGE_FAILED: "OAuth token exchange failed. Confirm app config and retry.",
  UNKNOWN_PROVIDER: "OAuth provider not configured. Contact an admin.",
  RATE_LIMITED: "Too many login attempts. Wait a minute and retry.",
  SESSION_CREATE_FAILED: "Server failed to create a session. Retry.",
  LOGIN_INIT_FAILED: "Server failed to start the OAuth flow. Retry.",
};

// Login is the provider chooser. The OAuth flow is initiated server-side:
// hitting /api/v1/auth/login/{provider} redirects to the IdP, which then
// hits the /callback endpoint. The SPA does not handle OAuth code/state
// directly; we just kick off the redirect.
export function Login() {
  const [params] = useSearchParams();
  const errorCode = params.get("error");
  const errorMessage = errorCode
    ? KNOWN_ERROR_MESSAGES[errorCode] ?? "Login failed. Retry, or ask an admin for help."
    : null;

  return (
    <div className="login-screen">
      <div className="login-card">
        <h1>Packyard Admin</h1>
        <p>Sign in with your operator identity provider.</p>

        {errorMessage && (
          <div className="error-banner" role="alert">
            {errorMessage}
          </div>
        )}

        <ProviderLinks />
      </div>
    </div>
  );
}

// ProviderLinks renders one sign-in link per configured provider, and nothing
// while the list is still loading.
function ProviderLinks() {
  // No retry: the failure message tells the operator to reload, so show it at
  // once. A retry would also spend time on a page that has nothing else to do.
  const providers = useQuery({
    queryKey: ["auth", "providers"],
    queryFn: fetchLoginProviders,
    retry: false,
  });

  // A failed background refetch keeps the earlier data, and those links still
  // work, so the error only matters while there is no data.
  if (!providers.data) {
    if (!providers.isError) return null;
    return (
      <div className="error-banner" role="alert">
        Could not load the sign-in options. Reload the page.
      </div>
    );
  }
  if (providers.data.length === 0) {
    return <p>No sign-in provider is configured. Ask the person who runs this Packyard.</p>;
  }
  return (
    <div className="login-providers">
      {/* rel="nofollow" so browser link prefetchers / chat-app unfurl
          bots don't consume token-bucket rate-limit slots and leave
          dangling OAuth state rows. */}
      {providers.data.map((p) => (
        <a key={p.name} href={loginHref(p)} rel="nofollow">
          Sign in with {p.label}
        </a>
      ))}
    </div>
  );
}
