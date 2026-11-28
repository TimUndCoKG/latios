## Latios
Latios is a minimal reverse proxy with support for TLS utilizing letsencrypt certs on the host system. It can serve static files or reverse proxy traffic, even supporting websockets.
All routes are stored in a postgres database that is displayed next to it.

Latios can only redirect to services that are available in the docker network "latios-network"

#### Authentication (Tapu)

Latios authenticates its admin UI (`/latios`) and API (`/latios-api`) via [Tapu](https://github.com/timsgarage/tapu) using OAuth 2.0 Authorization Code + PKCE. Local username/password login has been removed.

Setup:
1. In the Tapu admin UI, create a **service audience** (e.g. `latios`) and an **OAuth client** (e.g. `latios`) with redirect URI `https://<your-latios-domain>/latios-api/auth/callback`. Use a confidential client if you set `TAPU_CLIENT_SECRET`, otherwise a public client (PKCE only).
2. Configure latios via environment variables:
   - `TAPU_ISSUER_URL` — e.g. `https://auth.example.com`
   - `TAPU_CLIENT_ID` — the client ID from step 1
   - `TAPU_CLIENT_SECRET` — optional, for confidential clients
   - `TAPU_AUDIENCE` — the audience from step 1
   - `TAPU_REDIRECT_URI` — optional, defaults to `https://<DOMAIN>/latios-api/auth/callback`
3. For local development without a Tapu instance, set `TAPU_DEV_MODE=true` (refused when `ENVIRONMENT=live`).

#### Useful comamnds
1. docker pull ghcr.io/timundcokg/latios
2. docker compose up -d --force-recreate
3. docker exec -it latios /bin/sh
4. curl -o compose.yml https://raw.githubusercontent.com/TimUndCoKG/latios/refs/heads/main/docker-compose.yml
