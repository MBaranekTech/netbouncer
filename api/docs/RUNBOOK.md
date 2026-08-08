# NetBouncer RUNBOOK — on-call procedures

Emergency procedures for NetBouncer incidents. Target reader: the on-call
engineer at 3 a.m. For the architecture see [ARCHITECTURE.md](ARCHITECTURE.md);
this is "what to do right now".

## What you must know before touching anything

1. **Redis is only a projection.** The source of truth is ClickHouse (the
   `netbouncer_<env>` databases in the central ClickHouse). The reconciler in
   netbouncer-api converges Redis to ClickHouse every ~15 s. **Manually deleted
   Redis keys therefore come back within ~15 s** — never a fix, at most a
   diagnostic.
2. **Every environment is independent** (test/stage/prod): its own
   netbouncer-api, its own Redis, its own `netbouncer_<env>` database, its own kill
   switch. An intervention in one environment does not affect the others.
3. **The edge (OpenResty/Lua) fails open.** If Redis is down or unreadable,
   nothing gets blocked. That is intentional — and it doubles as the
   last-resort brake.
4. **Manual blocks ≠ automatic blocks.** The kill switch disables only the
   automatic ones (`source: scoring`); manual blocks (`source: dashboard`)
   keep working.

Propagation of changes to the edge: fast path immediately, reconciler ≤ ~15 s,
plus the L1 cache in the edge Lua (~15 s TTL). Budget for **~30 s worst case**.

---

## Scenario 1: Scoring went rogue (mass-blocking legitimate IPs)

### Step 1 — kill switch (seconds, reversible)

**Dashboard:** the **Kill switch** button in the top bar → fill in a reason →
confirm. The "Kill switch is engaged" banner = done.

**Without the dashboard (curl):**

```sh
# token = the "dashboard" entry from API_AUTH_TOKENS (the environment's secret store)
curl -X PUT http://<netbouncer-api-host>:8080/v1/killswitch \
  -H "Authorization: Bearer $TOKEN" \
  -d '{"enabled":true,"reason":"scoring runaway - INC-1234"}'
```

Effect (in that environment only):
- new writes with `source: scoring` get **HTTP 423**,
- already-written automatic blocks **stop being enforced** (the reconciler
  pulls them from Redis; the ClickHouse history stays),
- manual blocks keep working.

The kill switch is per environment — if scoring writes into several
environments, flip it in each of them.

### Step 2 — stop the source

```sh
kubectl -n <ns> scale deployment <netbouncer-scoring> --replicas=0
```

(The kill switch alone would be enough protection, but stopping scoring saves
the 423 spam and allows a calm fix.)

### Verification

```sh
curl -s -H "Authorization: Bearer $TOKEN" http://<api>:8080/v1/killswitch
# {"enabled":true,...}
kubectl -n <ns> exec deploy/<redis> -- redis-cli SMEMBERS blocked_ips
# (docker compose: docker compose exec redis redis-cli SMEMBERS blocked_ips)
# only manual blocks should remain
curl -s -H "Authorization: Bearer $TOKEN" "http://<api>:8080/v1/ip/<affected-ip>/status"
# decision: none (if only scoring was blocking it)
```

### Back to normal

1. Fix / redeploy scoring.
2. `curl -X PUT .../v1/killswitch -d '{"enabled":false,"reason":"fixed"}'`
   — automatic blocks still inside their window return to the edge within ~15 s.
3. `kubectl scale deployment <netbouncer-scoring> --replicas=1`
4. Toggle history: the table rows themselves —
   `SELECT * FROM netbouncer_<env>.killswitch ORDER BY changed_at DESC LIMIT 10`
   (who toggled it is in the netbouncer-api log; the Grafana chart = the
   `bouncer_killswitch_enabled` metric).

---

## Scenario 2: ALL blocking must be disabled immediately (nuclear)

When even the enforcement of manual blocks / the allowlist is wrong, or
netbouncer-api is down and the kill switch is unreachable:

```sh
# Lua fails open => no Redis = no blocking (in that environment)
kubectl -n <ns> scale deployment <redis> --replicas=0
# (docker compose: docker compose stop redis)
```

Consequences: the whitelist goes away too. The site runs unprotected.

**Return:** `kubectl scale deployment <redis> --replicas=1` (docker compose:
`docker compose start redis`) — the netbouncer-api reconciler refills Redis from
ClickHouse within ~15 s on its own; restore nothing by hand.

Alternative when the problem is in netbouncer-api itself (e.g. a runaway
reconcile): `kubectl scale deployment <netbouncer-api> --replicas=0` (docker
compose: `docker compose stop netbouncer-api`) — Redis then stays frozen in its
last state (no expirations!) and the edge keeps blocking from it.

---

## Scenario 3: A specific IP is blocked and should not be

```sh
# 1. Find out why (who blocks it and with what)
curl -s -H "Authorization: Bearer $TOKEN" "http://<api>:8080/v1/ip/1.2.3.4/status"
curl -s -H "Authorization: Bearer $TOKEN" "http://<api>:8080/v1/blocks/1.2.3.4/history"

# 2. Unblock (a new action=unblocked row in the history + immediate removal from Redis)
curl -X DELETE -H "Authorization: Bearer $TOKEN" \
  "http://<api>:8080/v1/blocks/1.2.3.4?reason=false+positive+INC-1234"

# 3. To keep it from coming back (scoring may block it again) — whitelist:
curl -X POST -H "Authorization: Bearer $TOKEN" http://<api>:8080/v1/whitelist \
  -d '{"value":"1.2.3.4","reason":{"note":"customer X, INC-1234"}}'
```

At the edge the whitelist takes precedence over everything — including future
blocks (individual IPs only), **and including CIDR ranges from the feed**.
When `status` returns `matched_range` instead of `matched_rule`, the IP fell
into a Spamhaus DROP range — do not unblock the range by hand (the next sync
would bring it back); the fix is whitelisting the specific IP:

```sh
# matched_range => the feed is blocking, not our block. Range history:
curl -s -H "Authorization: Bearer $TOKEN" \
  "http://<api>:8080/v1/ranges/1.10.16.0%2F20/history"
# and the exception for the customer (overrides the range):
curl -X POST -H "Authorization: Bearer $TOKEN" http://<api>:8080/v1/whitelist \
  -d '{"value":"1.10.16.5","reason":{"note":"customer X inside a DROP range, INC-1234"}}'
```

---

## Scenario 4: Redis looks broken / drifted from ClickHouse

**Never delete keys manually** (see point 1 above). The right procedure:

```sh
# force a full reconcile (it would run on its own within ~15 s anyway)
curl -X POST -H "Authorization: Bearer $TOKEN" http://<api>:8080/v1/reconcile

# compare: what Redis has vs. what the API thinks
kubectl -n <ns> exec deploy/<redis> -- redis-cli SMEMBERS blocked_ips
# (docker compose: docker compose exec redis redis-cli SMEMBERS blocked_ips)
curl -s -H "Authorization: Bearer $TOKEN" "http://<api>:8080/v1/blocks?active=true" | jq '.items[].value'
```

If the drift persists, check the API logs for `reconcile failed`:
`kubectl -n <ns> logs deploy/<netbouncer-api> | grep -i reconcile | tail`
(docker compose: `docker compose logs netbouncer-api | grep -i reconcile | tail`)

---

## Scenario 5: The Spamhaus DROP feed is broken

The sync is driven by a scheduler — e.g. a Kubernetes CronJob (twice a day) —
calling `POST /v1/feeds/spamhaus_drop/sync`. **A dead sync does not block
traffic** — the last snapshot stays enforced, it just goes stale. The alert is
on the `bouncer_feed_last_success_timestamp_seconds` metric (careful: after a
pod restart the series does not exist for a while; the alert must handle
`absent()`).

```sh
# feed status (in-memory — empty after an API restart until a sync runs)
curl -s -H "Authorization: Bearer $TOKEN" http://<api>:8080/v1/feeds | jq
# recent job runs and their logs (Kubernetes)
kubectl -n <ns> get jobs -l app.kubernetes.io/name=netbouncer-api
kubectl -n <ns> logs job/<netbouncer-api-feed-sync-...>
# manual sync (synchronous, returns added/removed)
curl -X POST -H "Authorization: Bearer $TOKEN" \
  http://<api>:8080/v1/feeds/spamhaus_drop/sync
```

Run history is in the ClickHouse table `sync_runs` — one row per attempt,
including a zero diff (`blocked_ranges` only records changes, so "nothing new
showed up today" does NOT mean the sync did not run):

```sql
SELECT created_at, status, records, added, removed, refreshed, invalid, error
FROM netbouncer_<env>.sync_runs
WHERE feed = 'spamhaus_drop'
ORDER BY created_at DESC
LIMIT 20
```

By return code:

| Code | What it means | What to do |
|---|---|---|
| `429` | a sync is running right now, one succeeded &lt;5 min ago, or the last attempt was &lt;30 s ago | wait — protection against a Spamhaus ban. After a FAILURE you may retry after just 30 s |
| `502` | the feed could not be downloaded/parsed, **or** it was rejected as untrustworthy (too broad a range, a mass delist) | check the API log: it distinguishes "truncated download", "broader than /8 floor", "would delist N of M". Nothing was written; the old snapshot stays in force |
| `500` | our fault (ClickHouse/Redis) | see Scenario 4 and `readyz` |
| `200` + `"skipped": true` | the kill switch is on — the sync deliberately skipped itself | not an error; re-run the sync once the kill switch is off |

If Spamhaus bans your egress IP (repeated downloads more often than 1×/h), the
sync will return 502 permanently and **will not heal on its own** — you have
to contact Spamhaus. That is why the schedule is never pushed below one hour.

---

## Diagnostics — cheat sheet

**API** (`$TOKEN` = the dashboard token from the `API_AUTH_TOKENS` secret):

| What | Command |
|---|---|
| Liveness / readiness | `curl http://<api>:8080/healthz` / `/readyz` (no token) |
| Kill switch state | `GET /v1/killswitch` |
| Effective decision for an IP | `GET /v1/ip/<ip>/status` |
| Active blocks (`q=` substring filter) | `GET /v1/blocks?active=true&q=1.2.3` |
| History of an IP | `GET /v1/blocks/<value>/history` |
| Read-model version (grows with every change) | `GET /v1/version` |

**Redis** (`kubectl exec deploy/<redis> -- redis-cli ...` or
`docker compose exec redis redis-cli ...`):

| What | Command |
|---|---|
| Is an IP blocked? | `SISMEMBER blocked_ips 1.2.3.4` |
| Dump the sets | `SMEMBERS blocked_ips` / `whitelist_ips` |
| Projection version | `GET bouncer:version` |

**ClickHouse (central)** — the full history (append-only tables = the audit
log):

```sql
-- latest blocklist manipulations
SELECT * FROM netbouncer_<env>.block_log ORDER BY created_at DESC LIMIT 20;
-- current state of one IP = its newest row
SELECT * FROM netbouncer_<env>.block_log WHERE ipv6 = toIPv6('1.2.3.4')
ORDER BY created_at DESC LIMIT 1;
-- current kill switch state (+ toggle history = the older rows)
SELECT * FROM netbouncer_<env>.killswitch ORDER BY changed_at DESC LIMIT 1;
```

---

## Where things live

- **Tokens** (`API_AUTH_TOKENS`): an environment variable on netbouncer-api —
  keep it in your secret store (Kubernetes Secret, a compose `.env` file, …).
  Format: `dashboard:<tok>,scoring:<tok>`.
- **Deployment/service names** (`<netbouncer-api>`, `<redis>`,
  `<netbouncer-scoring>`, namespace): depend on your deployment. In the bundled
  compose stack ([`deploy/docker-compose.yml`](../../deploy/docker-compose.yml))
  the services are `netbouncer-api` and `redis`.
- **Dashboard**: runs in every environment next to its API; log in with the
  dashboard token.
- API contract: [`../api/openapi.yaml`](../api/openapi.yaml).
