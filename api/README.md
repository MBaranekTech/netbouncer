# NetBouncer API

The control plane of **NetBouncer**, written in Go. It reads the blocklist from
**ClickHouse** (source of truth, full block history) and projects the
*currently active* blocks into **Redis** (read model), which the
[NGINX/Lua edge](../edge) reads on the hot path. It exposes a REST API for the
sibling applications **NetBouncer Dashboard** (web UI, manual blocks —
[`../dashboard`](../dashboard)) and any **scoring engine** that evaluates
access logs and blocks abusers automatically.

Verified end-to-end against [`../deploy/docker-compose.yml`](../deploy/docker-compose.yml):
block + fast path, IPv4/IPv6 normalization, unblock + history, whitelist
precedence, kill switch (423 + withdrawal from Redis + return), window expiry
via the reconciler, Prometheus metrics. Design details in
[`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md), API contract in
[`api/openapi.yaml`](api/openapi.yaml).

## Architecture in short

```
  Dashboard ─┐                ┌─────────────────────────┐
  Scoring   ─┴── REST/JSON ──►│  NetBouncer API (Go)    │──MULTI: SADD/SREM/INCR──► Redis (active state)
                              │  • sole ClickHouse      │                            ▲
                              │    writer               │                  nginx + Lua (OpenResty)
                              │  • reconciler (set ops) │
                              │  • /metrics (Prometheus)│
                              └───────────┬─────────────┘
                                          ▼
                        ClickHouse (block_log + blocked_ranges + whitelist + killswitch + sync_runs)
```

- **ClickHouse = authority + history.** Canonical DDL:
  [`../deploy/sql/netbouncer.sql`](../deploy/sql/netbouncer.sql). Tables are
  append-only and for each IP **the row with the latest `created_at` wins**:
  `block_log` is both blocklist and history (an unblock = a new
  `action=unblocked` row; a block applies only while `now()` is inside the
  `block_from`–`block_to` window), `whitelist` works the same way via
  `deleted`. There is no separate audit log — the history *is* the rows.
- **One database per environment:** each environment (test/stage/prod) gets its
  own `netbouncer_<env>` database and its own API instance next to a local
  Redis + nginx edge. The API is environment-blind — the environment is decided
  purely by the database in `CLICKHOUSE_DSN`.
- **Redis = rebuildable projection** of the currently active state:
  `blocked_ips`, `blocked_ranges` (CIDR ranges from feeds), `whitelist_ips`
  (takes precedence), `bouncer:version`. Exact IPs live in `block_log`; CIDR
  ranges separately in `blocked_ranges`. **Edge contract (nginx/Lua):**
  canonical strings (IPs as `ngx.var.remote_addr` returns them, CIDRs from
  `model.NormalizeCIDR`), the whitelist is checked **before** the blocklist,
  the local prefix matcher rebuilds **only when `bouncer:version` moves** (not
  per request), and nothing is counted at the edge (hit rate = access log in
  ClickHouse).
- **Spamhaus DROP feed:** sync is driven by a scheduler (Kubernetes CronJob,
  cron + curl, anything) calling `POST /v1/feeds/spamhaus_drop/sync` —
  synchronous, so a failed sync = a failed job. The API downloads
  `drop_v4.json` + `drop_v6.json` (Spamhaus allows at most 1×/h — mind your
  schedule), diffs the snapshot against `blocked_ranges` and writes only the
  changes (a delist = a `deleted=true` row — history stays, so "why did I get
  a 403 yesterday" remains answerable even after a range leaves the feed).
  `reason` carries `sblid`/`rir`. Ranges can also be blocked **manually from
  the dashboard** (`POST /v1/ranges`, source `dashboard`; same breadth floor
  as the feed, v4 max /8, v6 max /19): feed sync never touches them, the kill
  switch keeps them enforced, and the reconciler re-asserts them against the
  table's one-year TTL; `DELETE /v1/ranges/{cidr}` applies only to manual
  ranges. Membership changes are **written to Redis within the sync itself**
  (fast path + `bouncer:version` bump; a Redis write failure does not fail the
  sync — the reconciler converges). Every sync attempt also writes a row to
  **`sync_runs`** (ok / skipped / error, even on a zero diff) — "did the sync
  run today and what did it see?" is answerable straight from ClickHouse.
  Feed status: `GET /v1/feeds`. Data © Spamhaus Project — credit is required
  and is part of the response.
- **NetBouncer API is the sole ClickHouse writer.** The reconciler converges Redis
  with set operations; the fast path also runs on every write.
- **No block counters in the API** — how many times an IP was blocked is
  evaluated from the access log in ClickHouse. Prometheus (`/metrics`) exposes
  `bouncer_blocked_ips`, `bouncer_blocked_ranges`, `bouncer_killswitch_enabled`
  and per-feed `bouncer_feed_last_success_timestamp_seconds` /
  `bouncer_feed_records` (alert on a frozen sync).

## Kill switch

The emergency brake for a runaway scoring engine — `GET/PUT /v1/killswitch`
(a single button in the Dashboard). State lives in ClickHouse (append-only
`killswitch` table per environment database — every environment has its own
switch; Redis with `allkeys-lru` could evict the flag, and an env var would
need a deploy and have no history). While engaged:

- block writes with a `source` other than `dashboard` (i.e. scoring) get
  **HTTP 423**; the bulk endpoint rejects them per-item in the `errors` array,
- the reconciler withdraws automatic blocks from the Redis read model, so the
  edge stops enforcing them (flipping the switch triggers an immediate
  reconcile),
- manual (dashboard) blocks keep working; `GET /v1/ip/{ip}/status` takes the
  kill switch into account.

Turning it off brings back automatic blocks that are still inside their window
on the next reconcile. Switch history = the table rows + the
`bouncer_killswitch_enabled` metric. Emergency procedures (kill switch via
curl, stopping the scoring engine, fail-open) in
[`docs/RUNBOOK.md`](docs/RUNBOOK.md).

## Project structure

```
cmd/netbouncer-api/       # main: wiring, HTTP server, background loop
internal/
  api/                 # REST layer (router, handlers, middleware)
  config/              # configuration from env
  metrics/             # Prometheus gauges (blocked_ips, killswitch, feeds)
  model/               # domain types
  reconciler/          # ClickHouse→Redis sync + metrics refresh
  service/             # business logic (the sole writer)
  store/chstore/       # ClickHouse DAO
  store/redisstore/    # Redis read model
api/openapi.yaml       # REST contract (OpenAPI 3.1)
docs/ARCHITECTURE.md   # detailed design
docs/RUNBOOK.md        # on-call emergency procedures
```

## Development

Requires **Go 1.23+**:

```bash
go mod tidy          # fetch dependencies
make build           # or: go build ./cmd/netbouncer-api
make test            # go test ./...
make lint            # golangci-lint (optional)
```

No local Go toolchain? Run builds/tests in Docker:

```bash
docker run --rm -v "$PWD":/src -w /src -e GOFLAGS=-buildvcs=false \
  -e GOCACHE=/tmp/gocache golang:1.23-alpine \
  sh -c "go build ./... && go vet ./... && go test ./..."
```

Run the whole stack (edge + API + dashboard + Redis + ClickHouse):

```bash
cd ../deploy
docker compose up --build
```

The API then listens on `http://localhost:8080`. The DDL from
[`../deploy/sql/`](../deploy/sql) is applied automatically **only on the first
initialization** of the ClickHouse volume — after a DDL change the simplest
reset is `docker compose down -v && docker compose up --build`.

## Configuration (env)

| Variable | Default | Meaning |
|---|---|---|
| `API_LISTEN` | `:8080` | HTTP server address |
| `CLICKHOUSE_DSN` | – (required) | `clickhouse://user:pass@host:9000/netbouncer_<env>` — the database in the DSN selects the environment |
| `BOUNCER_REDIS_HOST` / `BOUNCER_REDIS_PORT` / `BOUNCER_REDIS_DB` / `BOUNCER_REDIS_PASSWORD` | `redis`/`6379`/`0`/– | Redis connection |
| `RECONCILE_INTERVAL` | `15s` | full ClickHouse→Redis reconcile period |
| `API_AUTH_TOKENS` | – | service tokens, format `dashboard:tok1,scoring:tok2` (empty = auth disabled) |
| `FEED_SPAMHAUS_V4_URL` / `FEED_SPAMHAUS_V6_URL` | official URLs | override for tests/mirrors (sync is triggered externally via `POST /v1/feeds/spamhaus_drop/sync`) |

## Authentication

No user accounts — every calling service holds a **static bearer token** from
`API_AUTH_TOKENS` (the label before the colon is logged as the actor). Clients
send `Authorization: Bearer <token>`; an invalid token gets 401. The dashboard
token is entered by the operator on the login screen (see
[`../dashboard`](../dashboard)). Generate a strong token with
`openssl rand -hex 32`. The dev stack in
[`../deploy/docker-compose.yml`](../deploy/docker-compose.yml) uses
`dev-dashboard-token` and `dev-scoring-token`.

## API

Full contract: [`api/openapi.yaml`](api/openapi.yaml). Endpoint overview in
[`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md) §6.

Examples:

```bash
curl -X POST http://localhost:8080/v1/blocks \
  -H "Authorization: Bearer dev-dashboard-token" \
  -H "Content-Type: application/json" \
  -d '{"value":"1.2.3.4","source":"dashboard","reason":{"note":"scanner"}}'

# full manipulation history of an IP
curl -H "Authorization: Bearer dev-dashboard-token" \
  http://localhost:8080/v1/blocks/1.2.3.4/history

# kill switch
curl -X PUT http://localhost:8080/v1/killswitch \
  -H "Authorization: Bearer dev-dashboard-token" \
  -d '{"enabled":true,"reason":"scoring engine misbehaving"}'
```

## Related

- **[`../dashboard`](../dashboard)** — web UI (React SPA), talks exclusively
  to this API.
- **[`../edge`](../edge)** — the boundary data plane (OpenResty + Lua + Redis)
  enforcing the read model described above.
