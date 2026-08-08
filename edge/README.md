# NetBouncer Edge (OpenResty + Lua)

The data plane. An NGINX/OpenResty layer that decides **allow or 403** for
every incoming request in sub-millisecond time, driven entirely by the Redis
read model that [`netbouncer-api`](../api) maintains.

## How a request is judged

```
whitelist_ips (SET)  ──►  exact match?  ──►  ALLOW (whitelist always wins)
blocked_ips   (SET)  ──►  exact match?  ──►  403
blocked_ranges (SET) ──►  in-memory CIDR radix match  ──►  403
otherwise            ──►  ALLOW
```

- **Exact IPs** are checked with pipelined `SISMEMBER` calls (one pooled
  keepalive connection, never one connection per request).
- **CIDR ranges** are never matched via Redis: each worker holds an in-memory
  matcher (vendored [lua-resty-ipmatcher](https://github.com/api7/lua-resty-ipmatcher),
  Apache-2.0) that is rebuilt **only when `bouncer:version` changes** — one
  `SMEMBERS` per version bump, not per request.
- **Verdicts are cached** in a `lua_shared_dict` under the current version, so
  a version bump invalidates the cache instantly while stale keys age out.
- **Version polling is amortized**: a shared-dict `add()` lock elects one
  request per `BOUNCER_POLL_INTERVAL` (across all workers) to do the Redis
  `GET` — everyone else reads the shared dict.

## Fail-open by design

The blocklist Redis runs `allkeys-lru` — keys may be evicted at any time and
the netbouncer-api reconciler restores them. Therefore, on **any** Redis error the
edge lets traffic through and backs off (`BOUNCER_ERROR_TTL`) instead of
hammering a down Redis on every request. Blocking is a protection layer, not
an availability dependency. Set `BOUNCER_FAIL_OPEN=false` if your threat model
prefers failing closed.

No hit counting happens here by design — blocked-request counts come from the
access log pipeline (ClickHouse), keeping the hot path free of writes.

## Configuration (env)

| Variable | Default | Meaning |
|---|---|---|
| `BOUNCER_REDIS_HOST` | – (module dormant if unset) | Redis host with the read model |
| `BOUNCER_REDIS_PORT` | `6379` | Redis port |
| `BOUNCER_REDIS_PASSWORD` | – | Redis AUTH password |
| `BOUNCER_REDIS_DB` | `0` | Redis database |
| `BOUNCER_REDIS_TIMEOUT` | `500` | cosocket timeout, ms |
| `BOUNCER_POLL_INTERVAL` | `10` | seconds between `bouncer:version` polls |
| `BOUNCER_CACHE_TTL` | `60` | verdict cache TTL, seconds |
| `BOUNCER_ERROR_TTL` | `2` | back-off after a Redis error, seconds |
| `BOUNCER_FAIL_OPEN` | `true` | allow traffic when Redis is unreachable |

Unset `BOUNCER_REDIS_HOST` and the module stays dormant — safe to bake into
images that only enable enforcement in some environments.

## Dropping it into an existing gateway

The module is deliberately self-contained:

1. Ship `lua/netbouncer.lua` + `lua/ipmatcher.lua` and add their directory to
   `lua_package_path`.
2. Declare `lua_shared_dict bouncer_cache 20m;` in the `http` block.
3. Declare the `env BOUNCER_*;` variables in the main context.
4. Make sure a `resolver` is available to the access phase (cosockets resolve
   the Redis hostname at request time).
5. Add the hook at `server` (or `http`) level:

   ```nginx
   access_by_lua_block {
       require("netbouncer").access()
   }
   ```

The access phase (rather than rewrite) is used so it composes with gateways
that already own `rewrite_by_lua` in their locations.
