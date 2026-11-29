## Latios
Latios is a minimal reverse proxy with support for TLS utilizing letsencrypt certs on the host system. It can serve static files or reverse proxy traffic, even supporting websockets.
All routes are stored in a postgres database that is displayed next to it.

Latios can only redirect to services that are available in the docker network "latios-network"

#### Authentication

Latios supports two auth modes, selected automatically at startup — it works
with or without Tapu:

- **Local mode** (default when `TAPU_ISSUER_URL` is not set): classic
  username/password login (`POST /latios-api/login`, HS256 session cookie,
  `LATIOS_SECRET_KEY`). A base `admin` user with a random password is created
  on first boot and printed to the logs. Use this to run latios standalone.
- **Tapu mode** (`TAPU_ISSUER_URL` set): OAuth 2.0 Authorization Code + PKCE
  against [Tapu](https://github.com/timsgarage/tapu); access tokens are
  verified per-request against the Tapu JWKS. Required env:
  `TAPU_ISSUER_URL`, `TAPU_CLIENT_ID`, `TAPU_AUDIENCE`; optional:
  `TAPU_CLIENT_SECRET` (confidential client), `TAPU_REDIRECT_URI`
  (defaults to `https://<DOMAIN>/latios-api/auth/callback`).
- **Dev mode**: `TAPU_DEV_MODE=true` accepts any token for local development
  (refused when `ENVIRONMENT=live`).

The login page (`/latios/login`) automatically shows the right flow based on
`GET /latios-api/auth/mode`.

#### Running Tapu and Latios on the same host (bootstrap)

Tapu has its own local login and admin UI, so there is no circular dependency:

1. Add a route in latios for your tapu host (e.g. `auth.example.com` →
   tapu container) with **`enforce_auth = false`** — tapu's own login
   protects its admin UI, so it stays reachable through the proxy without
   latios auth.
2. Open `https://auth.example.com/admin`, log in with tapu's local admin,
   and create the `latios` **audience** and **client** (redirect URI
   `https://<latios-domain>/latios-api/auth/callback`).
3. Set the `TAPU_*` env vars on latios and restart — latios switches to
   tapu mode. Optionally set `enforce_auth = true` on the tapu route
   afterwards if you want latios auth in front of tapu too.

#### Useful comamnds
1. docker pull ghcr.io/timundcokg/latios
2. docker compose up -d --force-recreate
3. docker exec -it latios /bin/sh
4. curl -o compose.yml https://raw.githubusercontent.com/TimUndCoKG/latios/refs/heads/main/docker-compose.yml
