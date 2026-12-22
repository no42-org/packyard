# Configuration

## Prerequisites

- Docker Compose v2 (`docker compose`)
- A domain pointing to your host with port 443 open (for Let's Encrypt TLS)
- `git` (to clone the repo)

For local development without a public domain, substitute a self-signed cert or use Traefik's local CA.

## Environment Variables

Packyard is configured via a `.env` file at the repository root. This file is never committed.

### Production

```dotenv
# TLS
ACME_EMAIL=ops@example.org
PKG_DOMAIN=pkg.example.org

# RustFS staging storage (generate with: openssl rand -hex 20)
RUSTFS_ACCESS_KEY=<generate>
RUSTFS_SECRET_KEY=<generate>
```

### Local Development

```dotenv
ACME_EMAIL=dev@localhost
RUSTFS_ACCESS_KEY=dev-access-key
RUSTFS_SECRET_KEY=dev-secret-key-value
```

### Advanced (auth service)

These are set via `compose.yml` or the auth container's environment. `RPM_DATA_ROOT` only needs overriding for a non-standard volume layout; the cache TTL is a tuning knob with a safe default:

| Variable | Default | Description |
|----------|---------|-------------|
| `RPM_DATA_ROOT` | `/data/rpm` | Root directory for RPM tree initialisation inside the auth container. Must match the mount point of the `rpm-data` volume. The auth service creates trees under `{RPM_DATA_ROOT}/rpm/{component}/{series}/{os_family}-{arch}/` — note the extra `rpm/` subdirectory level. |
| `PACKYARD_PUBLIC_COMPONENT_CACHE_TTL` | `30s` | How long forward-auth caches a component's `public` visibility in memory, so public package traffic is served without a database read and survives store outages shorter than this. Go duration syntax (`30s`, `2m`); `0` disables the cache; values above `1h` are rejected at startup. Only `public` results are cached, so private components always fail closed. This is also the revocation bound: a public-to-private change takes effect immediately on the instance that handled it and within one TTL on any other. |

### OIDC operator login

These configure one generic OpenID Connect issuer for the admin UI.
Set them in `.env`.
`compose.yml` forwards them to the auth container.
See [Generic OIDC (Pocket ID)](../ops/operator-onboarding.md#13-generic-oidc-pocket-id) for setup.

The first four form an all-or-nothing group.
Leave all four unset to disable the provider.
A partial group stops the auth service at startup.

| Variable | Default | Description |
|----------|---------|-------------|
| `PACKYARD_OIDC_ISSUER` | unset | Issuer URL, exactly as the issuer's discovery document states it. Must be `https`. Plain `http` is accepted only for a loopback host, for local testing. Any other value stops the service at startup. Under Compose, `localhost` is the auth container itself, so the loopback exception only works when the auth binary runs directly on the host or shares a network namespace with the issuer. |
| `PACKYARD_OIDC_CLIENT_ID` | unset | Client ID registered at the issuer. |
| `PACKYARD_OIDC_CLIENT_SECRET` | unset | Client secret registered at the issuer. |
| `PACKYARD_OIDC_REDIRECT_URI` | unset | `https://<ADMIN_DOMAIN>/api/v1/auth/callback/oidc`. Must match the callback URL registered at the issuer. |
| `PACKYARD_OIDC_NAME` | `OIDC` | Optional label for the login button. Setting it alone does not enable the provider. |

The issuer must enforce PKCE, because the provider sends no nonce.
The auth service requests the `openid email profile` scopes and requires the boolean claim `email_verified: true`.
It reads the discovery document on the first login, not at startup.
An unreachable issuer blocks OIDC logins but not package serving, and the next login attempt retries.

## Compose Override Files

Two scenarios are supported for non-production work — pick the override that matches what you're doing.

| File | Purpose |
|------|---------|
| `compose.yml` | Base configuration (production: TLS via Let's Encrypt, no host-port forwarding). |
| `compose.override.ci.yml` | **Plain-HTTP fast path** for CI runs and casual local development. No TLS; admin API exposed on `localhost:8080`, Prometheus metrics on `localhost:9090`. Used by `verify.sh`, the e2e tests, and the Getting Started walkthrough. |
| `compose.override.dev.yml` | **TLS-path debugging** override. Keeps the production TLS path with a self-signed fallback (`curl -k` required) and switches routing to PathPrefix-only rules so endpoints are reachable by IP or `localhost` without a real Host header / DNS entry. Use this when you're verifying TLS or Traefik routing behaviour — not for "just run the stack". |
