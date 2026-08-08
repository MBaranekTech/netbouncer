<p align="center">
  <img src="docs/images/logo.svg" alt="NetBouncer logo" width="110"/>
</p>

<h1 align="center">NetBouncer</h1>

<p align="center">
  <b>Real-time, edge-enforced IP blocking for high-traffic web platforms.</b><br/>
  Sub-millisecond verdicts at the NGINX edge · append-only audit history in ClickHouse ·<br/>
  self-healing Redis read model · threat-intel feeds · one-click kill switch.
</p>

<p align="center">
  <img alt="Go" src="https://img.shields.io/badge/Go-1.23+-00ADD8?logo=go&logoColor=white"/>
  <img alt="OpenResty" src="https://img.shields.io/badge/OpenResty-NGINX%20%2B%20LuaJIT-00b140?logo=nginx&logoColor=white"/>
  <img alt="React" src="https://img.shields.io/badge/React-19-61DAFB?logo=react&logoColor=black"/>
  <img alt="ClickHouse" src="https://img.shields.io/badge/ClickHouse-source%20of%20truth-FFCC01?logo=clickhouse&logoColor=black"/>
  <img alt="Redis" src="https://img.shields.io/badge/Redis-read%20model-DC382D?logo=redis&logoColor=white"/>
  <img alt="License" src="https://img.shields.io/badge/license-MIT-blue"/>
  <img alt="PRs welcome" src="https://img.shields.io/badge/PRs-welcome-brightgreen"/>
</p>

---

**NetBouncer** is a cloud-native, control-plane / data-plane split IP-blocking
platform: a **Go API** owns an append-only blocklist in **ClickHouse**,
projects the currently active blocks into **Redis**, and an **OpenResty
(NGINX + LuaJIT)** edge layer turns that read model into allow/403 decisions
on the hot path — with an in-memory CIDR radix matcher, shared-dict verdict
caching, and zero per-request range lookups. A **React dashboard** gives
operators search, one-click block/unblock, full per-IP forensic history,
whitelisting, and a big red **kill switch**.

Built for the brutal realities of production edge security:

- ⚡ **Sub-ms enforcement** — pipelined `SISMEMBER` + LuaJIT radix matching;
  CIDR ranges are matched in worker memory, never via Redis.
- 🧾 **Every decision is auditable** — append-only ClickHouse tables *are* the
  history; "why did this IP get a 403 last Tuesday?" is one SQL query away.
- 🔄 **Self-healing by design** — Redis is a disposable projection
  (`allkeys-lru`); a reconciler loop converges it back from ClickHouse every
  15 s. Delete every key and the system rebuilds itself.
- 🛡️ **Fail-open, not fail-down** — if Redis dies, traffic flows. Blocking is
  a protection layer, not an availability dependency (fail-closed is one env
  var away).
- 🌍 **Threat-intel ready** — built-in Spamhaus DROP feed sync (IPv4 + IPv6)
  with snapshot diffing, delist history, breadth guards against poisoned
  feeds, and re-assertion against TTL decay.
- 🚨 **One-click kill switch** — instantly suspends all automatic blocking
  (HTTP 423 for scoring writes + withdrawal from the edge) while manual blocks
  keep protecting; flip history preserved forever.
- 📊 **Prometheus-native** — gauges for active blocks, ranges, kill-switch
  state, and feed freshness; alert on a frozen sync in one rule.
- 🧩 **Drop-in edge module** — two Lua files + three nginx directives to add
  enforcement to any existing OpenResty gateway.

## Screenshots

| Blocked IPs | Forensic history per IP |
|---|---|
| ![Blocked IPs](docs/images/02-blocked-ips.png) | ![IP history](docs/images/03-ip-history.png) |

| Kill switch engaged | Whitelist |
|---|---|
| ![Kill switch](docs/images/06-killswitch-engaged.png) | ![Whitelist](docs/images/04-whitelist.png) |

## Architecture

```mermaid
flowchart LR
    subgraph Clients
        V[Visitors / Bots]
    end

    subgraph Edge["Edge (data plane)"]
        N["OpenResty<br/>NGINX + Lua<br/><i>allow / 403</i>"]
        APP[Your application]
    end

    subgraph Control["Control plane"]
        API["NetBouncer API (Go)<br/>sole writer · reconciler · /metrics"]
        R[("Redis<br/>read model<br/>blocked_ips · blocked_ranges<br/>whitelist_ips · version")]
        CH[("ClickHouse<br/>source of truth<br/>append-only history")]
    end

    subgraph Operators
        D["Dashboard (React)"]
        S["Scoring engine<br/>(optional, yours)"]
        F["Spamhaus DROP feed"]
    end

    V -->|HTTP| N
    N -->|allowed| APP
    N -.->|"SISMEMBER (pipelined)<br/>+ version poll"| R
    D -->|REST| API
    S -->|REST bulk| API
    F -->|"sync (scheduled)"| API
    API -->|"INSERT (append-only)"| CH
    API -->|"SADD/SREM + INCR version"| R
    API -->|"reconcile ≤15s"| R
```

**The flow of a block:** an operator (or your scoring engine, or the Spamhaus
feed) writes a block through the API → one INSERT into ClickHouse (history
forever) + an instant fast-path projection into Redis → the edge picks up the
version bump within seconds and starts answering 403 — while a periodic
reconciler guarantees convergence even after Redis evictions, crashes, or
missed events. Whitelist always wins. Match order at the edge:
**whitelist → exact IP → CIDR range**.

## Repository layout

| Directory | What it is |
|---|---|
| [`api/`](api) | Go control-plane service — REST API, ClickHouse writer, Redis reconciler, feed syncer, Prometheus metrics |
| [`edge/`](edge) | OpenResty data plane — `netbouncer.lua` enforcement module + standalone gateway config |
| [`dashboard/`](dashboard) | React SPA for operators — blocks, history, whitelist, kill switch |
| [`deploy/`](deploy) | `docker-compose.yml` full stack + canonical ClickHouse DDL |
| [`docs/`](docs) | Architecture deep-dive, on-call runbook, screenshots |

## Quickstart (5 minutes)

Requires Docker with the compose plugin. Clone, then:

```bash
cd deploy
docker compose up --build
```

| URL | What |
|---|---|
| http://localhost:8081 | demo app **protected by the edge** |
| http://localhost:3000 | dashboard — sign in with `dev-dashboard-token` |
| http://localhost:8080 | NetBouncer API (`/metrics`, `/healthz`) |

### Block yourself, watch the 403

```bash
# 1. The demo app answers happily
curl -i http://localhost:8081/          # 200 from whoami

# 2. Block your own IP (inside the compose network you appear as the gateway IP;
#    find it in the edge access log, or just block a test value and curl with it)
curl -X POST http://localhost:8080/v1/blocks \
  -H "Authorization: Bearer dev-dashboard-token" \
  -H "Content-Type: application/json" \
  -d '{"value":"172.18.0.1","source":"dashboard","reason":{"note":"testing at home"}}'

# 3. Within ~10 s (version poll) the edge starts refusing you
curl -i http://localhost:8081/          # HTTP/1.1 403 Forbidden, X-Netbouncer-Block: 1

# 4. Unblock — and check the audit trail it left behind
curl -X DELETE -H "Authorization: Bearer dev-dashboard-token" \
  "http://localhost:8080/v1/blocks/172.18.0.1?reason=done+testing"
curl -s -H "Authorization: Bearer dev-dashboard-token" \
  http://localhost:8080/v1/blocks/172.18.0.1/history | jq
```

Or do all of the above with clicks: open the dashboard, hit **BLOCK IP**,
watch the edge react, then open the IP's history page.

### Pull in real threat intel

```bash
curl -X POST -H "Authorization: Bearer dev-dashboard-token" \
  http://localhost:8080/v1/feeds/spamhaus_drop/sync
```

Thousands of CIDR ranges from the [Spamhaus DROP](https://www.spamhaus.org/blocklists/do-not-route-or-peer/)
list are now enforced at the edge — matched in-memory per worker, rebuilt only
when the read-model version moves. Schedule it (max 1×/h per Spamhaus policy)
with cron, a Kubernetes CronJob, or anything that can `curl`.

## Running it on AWS

The stack is a plain docker-compose app — a single EC2 instance is enough for
a lab:

1. Launch a small instance (t3.small+, Amazon Linux 2023 or Ubuntu), install
   Docker + the compose plugin.
2. `git clone` this repo, `cd deploy && docker compose up -d --build`.
3. In the instance's security group, open **8081** (protected demo app) and —
   only to your own IP — **3000** (dashboard) and **8080** (API). The
   dashboard token grants full API access: keep 3000/8080 off the public
   internet.
4. Replace the tokens in `deploy/docker-compose.yml`
   (`openssl rand -hex 32`), point `edge/nginx.conf`'s `proxy_pass` at your
   real app, and you have a working edge-blocking lab.

Growing out of the lab: run the edge + Redis close to your app (one pair per
environment), keep ClickHouse central, and give each environment its own
`netbouncer_<env>` database and API instance — the API is environment-blind by
design. See [`api/docs/ARCHITECTURE.md`](api/docs/ARCHITECTURE.md) for the
multi-environment topology.

## Design principles

1. **ClickHouse is the only authority.** Redis can be wiped at any moment and
   nothing is lost — the reconciler rebuilds it in seconds.
2. **The API is the sole writer.** Central validation, one audit trail, no
   split-brain.
3. **Append-only everything.** Unblock = a new row, not an UPDATE. The current
   state of an IP is simply its latest row; everything older is free history.
4. **Nothing is counted at the edge.** The hot path only reads; hit counts come
   from your access-log pipeline.
5. **Whitelist beats everything** — including threat-intel ranges, including
   future blocks. A customer caught inside a DROP range is one whitelist entry
   away from service.

## Observability

`GET /metrics` (Prometheus):

| Metric | Meaning |
|---|---|
| `bouncer_blocked_ips` | currently enforced exact-IP blocks |
| `bouncer_blocked_ranges` | currently enforced CIDR ranges |
| `bouncer_killswitch_enabled` | 0/1 — graph it to see when the brake was pulled |
| `bouncer_feed_last_success_timestamp_seconds{feed}` | alert when a feed sync freezes |
| `bouncer_feed_records{feed}` | ranges in the last successful snapshot |

## Documentation

- [`api/docs/ARCHITECTURE.md`](api/docs/ARCHITECTURE.md) — the full design:
  data model, reconciler algorithm, edge contract, multi-environment topology
- [`api/docs/RUNBOOK.md`](api/docs/RUNBOOK.md) — 3 a.m. procedures: runaway
  scoring engine, nuclear stop, false positives, feed failures
- [`api/api/openapi.yaml`](api/api/openapi.yaml) — REST contract (OpenAPI 3.1)
- [`edge/README.md`](edge/README.md) — dropping the Lua module into an
  existing gateway

## Credits & license

- CIDR matching: vendored [lua-resty-ipmatcher](https://github.com/api7/lua-resty-ipmatcher)
  (Apache-2.0).
- Threat intel: [Spamhaus DROP](https://www.spamhaus.org/blocklists/do-not-route-or-peer/)
  — data © The Spamhaus Project, credit required.
- Everything else: [MIT](LICENSE).
