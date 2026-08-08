# NetBouncer Dashboard

React-only web UI for the NetBouncer system. Talks directly to
[`netbouncer-api`](../api) (REST, contract in `../api/api/openapi.yaml`) —
there is no backend of its own.

## Features

- **Blocked IPs** (`/`) — currently active blocks from `GET /v1/blocks?active=true`
  with search and source/action filters, hit counters, expiry countdowns,
  manual block (IP or CIDR, block/challenge, duration, note) and unblock.
- **IP history** (`/blocks/:value`) — full append-only change history of one
  IP/CIDR from `GET /v1/blocks/{value}/history`, plus its current state and hits.
- **Whitelist** (`/allowlist`) — allowlist CRUD via `GET/POST /v1/allowlist` and
  `DELETE /v1/allowlist/{value}`. Editing a note re-posts the value (the API is
  append-only; the latest version wins). The allowlist takes precedence over all
  blocks at the edge.
- **Kill switch** — one button (top bar) that disables all automatic blocking
  via `PUT /v1/killswitch`, for when the scoring engine misbehaves. While
  engaged, the API rejects scoring/blacklist writes (HTTP 423) and the
  reconciler removes their blocks from the edge read model; manual blocks stay
  enforced. A red banner shows while it is engaged.

## Authentication — how to sign in

`netbouncer-api` has **no user accounts and no login endpoint**. It authenticates
its callers (Dashboard, Scoring) with **static service tokens** configured on
the API side:

```sh
# netbouncer-api environment — format "label:token,label:token"
API_AUTH_TOKENS="dashboard:<your-secret-token>,scoring:<another-token>"
```

The label (`dashboard`) becomes the audit-log actor; the token is the secret.

**To sign in:**

1. Open the dashboard (dev: http://localhost:3000).
2. You are redirected to `/login`, which asks for the **API token**.
3. Paste the *dashboard* token — the part after `dashboard:` in the API's
   `API_AUTH_TOKENS`. For the local dev stack
   (`../deploy/docker-compose.yml`) that is:

   ```
   dev-dashboard-token
   ```

4. The dashboard validates the token with a `GET /v1/version` call. If the API
   accepts it, the token is stored in the browser's `localStorage` and attached
   to every request as `Authorization: Bearer <token>`.

Notes:

- **Sign out** (top-right icon) just deletes the token from `localStorage`.
- If the token stops being valid (e.g. rotated on the API), the first `401`
  response clears it and redirects you back to `/login`.
- If the API runs with `API_AUTH_TOKENS` empty, auth is disabled — any
  non-empty token will pass (dev convenience; requests are labelled `anonymous`).
- To rotate: change the token in the API's `API_AUTH_TOKENS`, restart the API,
  sign in again with the new value. Generate a strong one with
  `openssl rand -hex 32`.
- The token grants full API access and lives in `localStorage` — run the
  dashboard on an **internal network** only.

## Development

```sh
# 1. Start the API + Redis + ClickHouse
cd ../deploy && docker compose up --build
# 2. Start the dashboard (proxies /v1 -> localhost:8080, see vite.config.ts)
npm install
npm run dev
```

Open http://localhost:3000 and sign in with `dev-dashboard-token`.

No Node on the host? Run it in Docker instead:

```sh
docker run --rm -it --network host -v "$PWD":/app -w /app node:22-alpine \
  sh -c "npm install && npm run dev"
```

Note: ClickHouse only applies the DDL (`deploy/sql/netbouncer.sql`) on first
init of its volume. After a schema change, recreate the volume:
`docker compose down -v && docker compose up --build`.

## Production build

```sh
docker build -t netbouncer-dashboard .
```

Nginx serves the static SPA and proxies `/v1/` to `netbouncer-api:8080`
(see `nginx.conf` — adjust the upstream host to your environment). The
dashboard token is entered by the operator at login; it is never baked into
the image or served by nginx.

## Project structure

```
src/
  api.ts                  # typed client for the netbouncer-api /v1 contract
  auth.ts                 # token storage (localStorage)
  format.ts               # date/reason/expiry display helpers
  App.tsx                 # routes + auth guard
  components/
    Layout.tsx            # app bar, nav, kill-switch banner
    KillSwitchControl.tsx # the kill-switch button + confirm dialog
    BlockDialog.tsx       # manual block form (POST /v1/blocks, source=manual)
    AllowDialog.tsx       # whitelist add/edit form
    ConfirmDialog.tsx     # generic destructive-action confirmation
  pages/
    Login.tsx             # token entry + validation
    BlocksPage.tsx        # active/all blocks list
    BlockDetailPage.tsx   # one value: current state + full history
    AllowlistPage.tsx     # whitelist CRUD
```
