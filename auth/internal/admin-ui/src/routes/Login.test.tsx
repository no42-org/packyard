/*
 * Copyright 2026 Ronny Trommer <ronny@no42.org>
 * SPDX-License-Identifier: GPL-3.0-or-later
 */

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { expect, it } from "vitest";

import { Login } from "./Login";

it("keeps the sign-in links when a background refetch fails", () => {
  const queryKey = ["auth", "providers"];
  const client = new QueryClient();
  client.setQueryData(queryKey, [{ name: "oidc", label: "Pocket ID" }]);
  client.getQueryCache().find({ queryKey })!.setState({ status: "error", error: new Error("HTTP 500") });

  const html = renderToStaticMarkup(
    <QueryClientProvider client={client}>
      <MemoryRouter>
        <Login />
      </MemoryRouter>
    </QueryClientProvider>,
  );

  expect(html).toContain('href="/api/v1/auth/login/oidc"');
  expect(html).not.toContain("Could not load the sign-in options");
});
