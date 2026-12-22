/*
 * Copyright 2026 Ronny Trommer <ronny@no42.org>
 * SPDX-License-Identifier: GPL-3.0-or-later
 */

import { afterEach, describe, expect, it, vi } from "vitest";

import { fetchLoginProviders, loginHref } from "./providers";

function stubFetch(status: number, body: unknown) {
  const fetchMock = vi.fn(async () => new Response(JSON.stringify(body), { status }));
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("loginHref", () => {
  it("points at the login endpoint of the provider", () => {
    expect(loginHref({ name: "oidc", label: "Pocket ID" })).toBe("/api/v1/auth/login/oidc");
  });

  it("percent-encodes the name", () => {
    expect(loginHref({ name: "a/b", label: "x" })).toBe("/api/v1/auth/login/a%2Fb");
  });
});

describe("fetchLoginProviders", () => {
  it("resolves to the configured providers", async () => {
    const providers = [{ name: "oidc", label: "Pocket ID" }];
    const fetchMock = stubFetch(200, providers);
    await expect(fetchLoginProviders()).resolves.toEqual(providers);
    expect(fetchMock).toHaveBeenCalledWith("/api/v1/auth/providers", expect.anything());
  });

  it("rejects when the request is rate limited", async () => {
    stubFetch(429, { code: "RATE_LIMITED", message: "slow down" });
    await expect(fetchLoginProviders()).rejects.toThrow("HTTP 429");
  });

  it("rejects on a server error", async () => {
    stubFetch(500, []);
    await expect(fetchLoginProviders()).rejects.toThrow("HTTP 500");
  });

  it("rejects a successful response that is not a list", async () => {
    stubFetch(200, { message: "from a proxy" });
    await expect(fetchLoginProviders()).rejects.toThrow("not a list");
  });
});
