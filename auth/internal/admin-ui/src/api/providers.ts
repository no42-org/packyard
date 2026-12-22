/*
 * Copyright 2026 Ronny Trommer <ronny@no42.org>
 * SPDX-License-Identifier: GPL-3.0-or-later
 */

export interface LoginProvider {
  name: string;
  label: string;
}

// loginHref is the URL that starts the sign-in flow for a provider. It is a
// full page navigation, not an API call.
export function loginHref(p: LoginProvider): string {
  return `/api/v1/auth/login/${encodeURIComponent(p.name)}`;
}

// fetchLoginProviders returns the sign-in providers the server has configured.
// It rejects when the server does not answer with a list.
export async function fetchLoginProviders(): Promise<LoginProvider[]> {
  // Plain fetch, not apiFetch: this is a public call made from the login page,
  // so it must never trigger the shared redirect-to-login on a 401.
  const res = await fetch("/api/v1/auth/providers", { headers: { Accept: "application/json" } });
  if (!res.ok) {
    throw new Error(`HTTP ${res.status}`);
  }
  // A proxy or error path can answer 200 with something other than the list.
  const body: unknown = await res.json();
  if (!Array.isArray(body)) {
    throw new Error("login providers response is not a list");
  }
  return body as LoginProvider[];
}
