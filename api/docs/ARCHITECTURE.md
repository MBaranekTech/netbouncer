# NetBouncer API — Architecture

Status: **binding design contract** for the **Scoring** and **Dashboard**
components. For the API contract see [`../api/openapi.yaml`](../api/openapi.yaml).

## 1. Role and placement

NetBouncer API is the **control and projection layer** between ClickHouse (the
source of truth) and Redis (the read model consumed at the edge by
OpenResty/Lua — [`edge/lua/netbouncer.lua`](../../edge/lua/netbouncer.lua)).

**Topology (the "database per environment" variant):** ClickHouse and Scoring
run **only in the ops cluster** (one central ClickHouse). The edge (OpenResty +
Redis) runs **in every environment** (test/stage/prod). Each environment gets
**its own database** in the central ClickHouse — `netbouncer_test` /
`netbouncer_stage` / `netbouncer_prod` — and **its own NetBouncer API instance** whose
`CLICKHOUSE_DSN` points at that database; the API reaches the central
ClickHouse over an outbound connection (the same path a log shipping pipeline
already uses). **The API is environment-blind** — it does not know other
environments exist; isolation comes from the separate databases (enforceable
with per-database grants). Redis never leaves its cluster, and an outage or
compromise of one instance cannot affect the other environments.

```
        ops cluster (central)                 each environment (testing / staging / production)
  ┌───────────────────────────────┐       ┌──────────────────────────────────────────────────────┐
  │  NetBouncer Scoring ──────────┼─REST──┼─► ┌───────────────────────────┐                      │
  │                               │       │   │   NetBouncer API (Go)     │──MULTI──►  Redis     │
  │  ClickHouse ◄─────────────────┼─reads─┼───│  DSN → netbouncer_<env>   │            (local    │
  │   netbouncer_test             │ writes│   │  • ClickHouse writer      │             read     │
  │   netbouncer_stage            │       │   │  • reconciler + metrics   │ SISMEMBER  model)    │
  │   netbouncer_prod             │       │   └────────────▲──────────────┘              ▲       │
  │  (+ access logs — block hit   │       │                │ REST                        │       │
  │   counts are derived there)   │       │       NetBouncer Dashboard    OpenResty + Lua (edge) │
  └───────────────────────────────┘       └──────────────────────────────────────────────────────┘
```

### Settled rules
- **ClickHouse is the single authority.** Redis is a projection that can be
  rebuilt at any time (it runs with `maxmemory 256mb` + `allkeys-lru` and may
  evict keys). The API must be able to regenerate Redis from scratch.
- **NetBouncer API is the only writer to ClickHouse.** Both the Dashboard and
  Scoring write blocks exclusively through the API (Scoring via the bulk
  endpoint). Nothing else writes to the blocklist tables. → central validation,
  audit, immediate projection. "Only writer" = the netbouncer-api instance of a
  given environment; each writes exclusively to its own database.
- **Database per environment:** a rule's identity is just its `value` inside
  the `netbouncer_<env>` database. A global block (e.g. importing a public
  blacklist) = a separate write into each environment (the fan-out is the
  client's job — Dashboard/Scoring — not the API's).
- **The allowlist takes precedence over the blocklist** (it is checked first).

## 2. Data model in ClickHouse

**The canonical DDL lives in [`deploy/sql/netbouncer.sql`](../../deploy/sql/netbouncer.sql).**
This document describes only the semantics — when they disagree, the DDL wins.

**ClickHouse keeps the full history of manipulations; Redis holds only the
currently active state.** All tables are **append-only** (a change = INSERT,
never UPDATE), and for each IP the **row with the newest `created_at`**
decides — older rows are just history. There is no separate audit_log: the
manipulation history is the rows themselves.

- **`block_log`** — blocklist and history in one. `ipv6 IPv6` (individual IPs
  only; IPv4 is stored IPv4-mapped), `action` `'blocked'|'unblocked'` (later
  `'challenged'`), `source` `'dashboard'|'scoring'`, a `block_from`–`block_to`
  window, `reason` (JSON), `created_at`. Unblocking = a new row with
  `action='unblocked'`. **An IP is blocked** exactly when its *newest* row has
  `action='blocked'` and `now()` falls inside the window:

  ```sql
  SELECT * FROM block_log
  WHERE (ipv6, created_at) IN (
      SELECT ipv6, max(created_at) FROM block_log GROUP BY ipv6
  )
    AND action = 'blocked'
    AND now() BETWEEN block_from AND block_to
  ```

  For each IP the newest row is selected first, and **then** the filter is
  applied — filtering the raw rows would "resurrect" an IP whose newest row
  unblocked it while an older row's window is still open. Retention is 2 years
  (TTL on quarterly partitions), fsync after insert (a block must not
  disappear on a crash).

- **`whitelist`** — same pattern: `ipv6`, `reason`, `created_at`, `deleted`.
  An exception is in effect when the newest row has `deleted=false`; removal =
  a new row with `deleted=true`. **Takes precedence over the blocklist.**

- **`killswitch`** — `enabled` + `changed_at` (ReplacingMergeTree, last row
  wins; read with `ORDER BY changed_at DESC LIMIT 1`). An empty table = off.
  No actor/reason column — the toggle history is the rows themselves (plus a
  Grafana chart via the metric, see §5).

- **`blocked_ranges`** — blocked CIDR ranges from external feeds (Spamhaus
  DROP), same pattern as the whitelist: `cidr` (a canonical string from
  `model.NormalizeCIDR` — the masked network address), `source`
  (`'spamhaus_drop'`, automatic → subject to the kill switch), `reason` (JSON;
  for DROP `sblid` + `rir`), `created_at`, `deleted`. A delist = a new row with
  `deleted=true` — history stays, so "why did a visitor get a 403 yesterday"
  remains answerable even after the range left the feed. Ranges are written
  **exclusively by the internal feed syncer** (`internal/feed`; snapshot diff,
  never truncate; an empty/truncated download is rejected). Scheduling lives
  outside the API — a Kubernetes CronJob or any scheduler calls the
  synchronous `POST /v1/feeds/{feed}/sync`. The API offers no client-facing
  endpoint for writing ranges. The history has a 1-year TTL — safe **only
  thanks to re-assertion**: the sync re-inserts the row of any active range
  older than ~90 days, otherwise the TTL would silently unblock a range that
  has sat unchanged in the feed for over a year.

`block_log` holds only individual IP addresses; CIDR ranges live separately in
`blocked_ranges`. An IP blocked in both stage and prod = a row in
`netbouncer_stage` and one in `netbouncer_prod` (the feed syncer runs inside each
environment's API instance, so the fan-out happens naturally).

## 3. Redis read model (what Lua reads)

Canonical IP strings (`model.NormalizeIP` — IPv4 dotted-quad, IPv6 per
RFC 5952) so the edge can compare them directly against `ngx.var.remote_addr`.

| Key | Type | Contents |
|---|---|---|
| `blocked_ips` | SET | currently blocked IPs → `SISMEMBER` (fast path) |
| `blocked_ranges` | SET | currently blocked CIDR ranges (canonical strings); Lua rebuilds its prefix matcher (lua-resty-iputils or similar) from them on a version change — per-request matching happens in memory, not through Redis |
| `whitelist_ips` | SET | whitelist exceptions, **checked first** |
| `bouncer:version` | STRING | `INCR` on every change → Lua reloads only when it moves |

> Note: the edge module [`edge/lua/netbouncer.lua`](../../edge/lua/netbouncer.lua)
> implements this contract in full: whitelist → exact IP → CIDR range, with a
> version-gated matcher rebuild and fail-open behavior when Redis is
> unreachable. There are no counters at the edge — how many times an IP was
> blocked is derived from `access_log` in ClickHouse (§5).

## 4. Write path and reconciler

Because the API is the only writer, there are two paths:

**A) Fast path (event-driven, on every write through the API):**
```
1. input validation (IP, timestamps, enums)
2. INSERT the row into ClickHouse (block_log / whitelist)
3. MULTI: delta into Redis (SADD/SREM) + INCR bouncer:version; EXEC
```

**B) Full reconcile (periodic backstop + expiry):** because nothing external
fires an event when a block expires (`block_to`), a loop runs (interval, e.g.
10–15 s) that converges the **local** Redis to ClickHouse using **set
operations**:

```
desired = { blocked_ips:    active blocks from netbouncer_<env>
                            (minus automatic sources while the kill switch is on),
            blocked_ranges: active CIDR ranges (the kill switch pulls these too),
            whitelist_ips:  whitelist exceptions in effect }
for each set S:
    current = SMEMBERS S
    toAdd   = desired[S] \ current
    toRem   = current    \ desired[S]
MULTI:
    SADD/SREM per set (pipelined)
    if anything changed → INCR bouncer:version
EXEC
+ refresh Prometheus gauges (§5)
```

The reconciler is idempotent and fully state-convergent: it repairs any drift
(keys evicted by LRU, expired blocks, a fast-path outage). Expiry granularity
= the loop interval.

## 5. Observability (no counters in the API)

**Block counts are not read from the API.** How many times an IP address was
actually blocked is derived from `access_log` in ClickHouse (Scoring/Grafana)
— the edge counts nothing and the API has no iteration/drain logic.

The Prometheus exporter (`GET /metrics`, unauthenticated) deliberately exposes
only:

| Metric | Type | Meaning |
|---|---|---|
| `bouncer_blocked_ips` | gauge | total number of currently blocked IPs (size of the read model) |
| `bouncer_blocked_ranges` | gauge | number of currently blocked CIDR ranges |
| `bouncer_killswitch_enabled` | gauge 0/1 | kill switch state — Grafana shows the history of when it was active |
| `bouncer_feed_last_success_timestamp_seconds{feed}` | gauge | unix time of the last successful feed sync — **alert when it stops moving** (a dead sync silently keeps enforcing the last snapshot) |
| `bouncer_feed_records{feed}` | gauge | number of ranges in the last successful snapshot |

Gauges are refreshed on every reconcile cycle (~15 s); the feed gauges on
every successful sync.

## 6. Public API

REST + JSON, contract in [`../api/openapi.yaml`](../api/openapi.yaml). Overview:

| Method | Path | Consumer | Purpose |
|---|---|---|---|
| GET | `/v1/blocks` | Dashboard | latest state per IP (source/action/active filters, pagination) |
| POST | `/v1/blocks` | Dashboard, Scoring | create a block (row with `action=blocked`) |
| POST | `/v1/blocks/bulk` | Scoring | bulk blocks |
| GET | `/v1/blocks/{value}` | both | current state of an IP (its newest row) |
| DELETE | `/v1/blocks/{value}` | Dashboard | unblock (new row with `action=unblocked`) |
| GET | `/v1/blocks/{value}/history` | Dashboard | full manipulation history of an IP |
| GET | `/v1/ip/{ip}/status` | both | effective decision (allow/block/none) incl. CIDR match — "why am I getting a 403" |
| GET | `/v1/ranges` | Dashboard | latest state per CIDR range (source/active/q filters, pagination) |
| GET | `/v1/ranges/{value}/history` | Dashboard | full history of a range (URL-encode the `/` in the path) |
| GET | `/v1/feeds` | Dashboard, ops | feed sync status (last run, count, error, Spamhaus credit) |
| POST | `/v1/feeds/{feed}/sync` | scheduler (e.g. a Kubernetes CronJob), ops | synchronous feed sync (200 + result; non-2xx = failed job; `skipped=true` under the kill switch is intentional) |
| GET/POST/DELETE | `/v1/whitelist[/{value}]` | Dashboard | whitelist management (removal = row with `deleted=true`); a whitelist exception is the escape hatch for an IP caught in a feed range |
| GET/PUT | `/v1/killswitch` | Dashboard | emergency brake for automatic blocks, per environment (scoring writes → 423; the reconciler pulls automatic blocks from Redis; PUT triggers an immediate reconcile) |
| POST | `/v1/reconcile` | ops | forced full reconcile |
| GET | `/v1/version` | Lua/ops | current `bouncer:version` |
| GET | `/healthz`, `/readyz`, `/metrics` | ops | health + Prometheus (§5) |

`{value}` values are individual IP addresses (IPv4/IPv6). Service-to-service
authentication: a bearer token in the header (see the OpenAPI
`securitySchemes`); the actor is logged. Change history = the append-only rows
of the tables themselves (no audit_log).

## 7. Configuration and deployment

A Go service, containerized on the same Docker network as Redis (Redis
publishes no host port). Configured via env:

| Env | Default | Meaning |
|---|---|---|
| `BOUNCER_REDIS_HOST` / `BOUNCER_REDIS_PORT` / `BOUNCER_REDIS_DB` / `BOUNCER_REDIS_PASSWORD` | `redis`/`6379`/`0`/– | local Redis connection |
| `CLICKHOUSE_DSN` | – | connection to the central ClickHouse; the database in the DSN selects the environment (`.../netbouncer_prod`) |
| `RECONCILE_INTERVAL` | `15s` | full-reconcile period |
| `API_LISTEN` | `:8080` | HTTP listen address |
| `API_AUTH_TOKENS` | – | tokens for Dashboard/Scoring |
| `FEED_SPAMHAUS_V4_URL` / `FEED_SPAMHAUS_V6_URL` | official URLs | override for tests/mirrors (the sync schedule lives in the scheduler — a Kubernetes CronJob or similar; at most 1×/h per Spamhaus policy) |

A full local stack (edge + API + dashboard + Redis + ClickHouse + a demo
backend) is in [`deploy/docker-compose.yml`](../../deploy/docker-compose.yml).

## 8. Open items

- The `reason` JSON schema (to be agreed with Scoring).
- `action='challenged'` (Turing test) — the DDL already accounts for it; the
  edge and API format is out of scope for now.
- A cap on manual block duration from the Dashboard (DDL TODO: max 1 hour?).
- Authentication/RBAC — plain per-service tokens for now.
- Exposing the per-environment API instances to Dashboard/Scoring from the
  ops cluster (an internal ingress with TLS + bearer token); the network path
  from each environment to the central ClickHouse for the API (the same route
  as the log shipping pipeline — verify security groups/firewall rules).
