-- NetBouncer edge enforcement — blocks requests from IPs and CIDR ranges managed
-- by netbouncer-api.
--
-- Redis read model (authoritative contract: api/docs/ARCHITECTURE.md §3):
--   whitelist_ips    SET     exact IPs, checked FIRST — a whitelisted IP always passes
--   blocked_ips      SET     exact IPs (SISMEMBER fast path)
--   blocked_ranges   SET     CIDR strings — matched via an in-memory matcher,
--                            never a per-request Redis call
--   bouncer:version  STRING  INCRed by netbouncer-api on every change; the matcher
--                            and verdict cache reload only when it moves
--
-- Members are canonical strings (IPv4 dotted quad, IPv6 RFC 5952) that compare
-- directly to ngx.var.remote_addr. Match order: whitelist -> exact IP -> range.
--
-- Fail-open: the blocklist Redis runs allkeys-lru (keys may vanish; the
-- netbouncer-api reconciler restores them), so on any Redis error traffic is
-- allowed and the error is cached briefly to avoid hammering a down Redis on
-- every request. No hit counting here BY DESIGN — blocked-request counts come
-- from the access log in ClickHouse.
--
-- Invoked via access_by_lua_block (see ../nginx.conf). There is no
-- init_worker timer by design — the module stays compatible with images that
-- already own init_worker_by_lua (auto_ssl, prometheus, ...): version polling
-- is amortized over requests — one Redis GET per POLL_INTERVAL across all
-- workers, elected via a shared-dict add() lock.

local redis = require "resty.redis"
local ipmatcher = require "ipmatcher"

local REDIS_HOST = os.getenv("BOUNCER_REDIS_HOST")
local REDIS_PORT = tonumber(os.getenv("BOUNCER_REDIS_PORT") or "") or 6379
local REDIS_PASSWORD = os.getenv("BOUNCER_REDIS_PASSWORD")
local REDIS_DB = tonumber(os.getenv("BOUNCER_REDIS_DB") or "") or 0
local REDIS_TIMEOUT = tonumber(os.getenv("BOUNCER_REDIS_TIMEOUT") or "") or 500 -- ms
local POLL_INTERVAL = tonumber(os.getenv("BOUNCER_POLL_INTERVAL") or "") or 10 -- s
local CACHE_TTL = tonumber(os.getenv("BOUNCER_CACHE_TTL") or "") or 60 -- s
local ERROR_TTL = tonumber(os.getenv("BOUNCER_ERROR_TTL") or "") or 2 -- s
local FAIL_OPEN = (os.getenv("BOUNCER_FAIL_OPEN") or "true") == "true"

local KEY_WHITELIST = "whitelist_ips"
local KEY_BLOCKED_IPS = "blocked_ips"
local KEY_BLOCKED_RANGES = "blocked_ranges"
local KEY_VERSION = "bouncer:version"

local DICT_VERSION = "bouncer:version"  -- last bouncer:version seen, shared across workers
local DICT_POLL_LOCK = "bouncer:poll"   -- add() elects one polling request per POLL_INTERVAL
local DICT_REDIS_DOWN = "bouncer:down"  -- error backoff marker (ERROR_TTL)

local dict = ngx.shared.bouncer_cache

-- Per-worker range matcher; rebuilt only when bouncer:version moves. Built
-- aside and swapped on success only, so there is never an empty-list window
-- and a failed rebuild keeps the previous matcher serving.
local matcher
local matcher_version

local _M = {}


local function connect()
  local red = redis:new()
  red:set_timeout(REDIS_TIMEOUT)

  local ok, err = red:connect(REDIS_HOST, REDIS_PORT)
  if not ok then
    return nil, "connect " .. REDIS_HOST .. ": " .. (err or "unknown")
  end

  if REDIS_PASSWORD and REDIS_PASSWORD ~= "" then
    local res, auth_err = red:auth(REDIS_PASSWORD)
    if not res then
      red:close()
      return nil, "auth: " .. (auth_err or "unknown")
    end
  end

  if REDIS_DB ~= 0 then
    local res, select_err = red:select(REDIS_DB)
    if not res then
      red:close()
      return nil, "select db: " .. (select_err or "unknown")
    end
  end

  return red
end


-- Pooled keepalive instead of close(): request bursts reuse pooled connections
-- rather than opening new ones toward the single Redis master (per-request
-- connection storms are a classic driver of Redis maxclients exhaustion).
local function release(red)
  local ok, err = red:set_keepalive(10000, 32)
  if not ok then
    ngx.log(ngx.WARN, "[netbouncer] set_keepalive failed: ", err)
  end
end


local function redis_error(err)
  ngx.log(ngx.ERR, "[netbouncer] redis error (fail-", FAIL_OPEN and "open" or "closed", "): ", err)
  dict:set(DICT_REDIS_DOWN, 1, ERROR_TTL)
end


-- One request per POLL_INTERVAL (across all workers) refreshes the shared
-- version marker; everyone else just reads it from the dict.
local function poll_version()
  if not dict:add(DICT_POLL_LOCK, 1, POLL_INTERVAL) then
    return
  end

  if dict:get(DICT_REDIS_DOWN) then
    return
  end

  local red, err = connect()
  if not red then
    redis_error(err)
    return
  end

  local ver, get_err = red:get(KEY_VERSION)
  if get_err then
    red:close()
    redis_error("GET " .. KEY_VERSION .. ": " .. get_err)
    return
  end
  release(red)

  if ver == ngx.null then
    -- key evicted (allkeys-lru) or not created yet; the reconciler restores it
    ver = "0"
  end

  local ok, set_err = dict:set(DICT_VERSION, ver)
  if not ok then
    ngx.log(ngx.ERR, "[netbouncer] failed to store version in bouncer_cache: ", set_err)
  end
end


-- Rebuild this worker's range matcher if the shared version moved. Each worker
-- pays one SMEMBERS + build per version change (Spamhaus DROP is a few
-- thousand CIDRs — single-digit ms).
local function refresh_matcher()
  local ver = dict:get(DICT_VERSION)
  if not ver or ver == matcher_version then
    return
  end

  if dict:get(DICT_REDIS_DOWN) then
    return
  end

  local red, err = connect()
  if not red then
    redis_error(err)
    return
  end

  local ranges, smembers_err = red:smembers(KEY_BLOCKED_RANGES)
  if not ranges then
    red:close()
    redis_error("SMEMBERS " .. KEY_BLOCKED_RANGES .. ": " .. (smembers_err or "unknown"))
    return
  end
  release(red)

  local new_matcher, build_err = ipmatcher.new(ranges)
  if not new_matcher then
    -- one malformed member aborts the build; keep the previous matcher serving
    ngx.log(ngx.ERR, "[netbouncer] range matcher build failed (keeping previous): ", build_err)
    return
  end

  matcher = new_matcher
  matcher_version = ver
  ngx.log(ngx.INFO, "[netbouncer] range matcher rebuilt: version=", ver, " ranges=", #ranges)
end


-- whitelist -> exact IP -> range. Verdicts are cached under the current
-- version, so a version bump takes effect immediately (stale-version keys just
-- age out via TTL / LRU).
local function is_blocked(ip)
  local ver = dict:get(DICT_VERSION) or "0"
  local cache_key = ver .. ":" .. ip

  local cached = dict:get(cache_key)
  if cached ~= nil then
    return cached == 1
  end

  if dict:get(DICT_REDIS_DOWN) then
    return not FAIL_OPEN
  end

  local red, err = connect()
  if not red then
    redis_error(err)
    return not FAIL_OPEN
  end

  red:init_pipeline(2)
  red:sismember(KEY_WHITELIST, ip)
  red:sismember(KEY_BLOCKED_IPS, ip)
  local results, pipeline_err = red:commit_pipeline()
  if not results then
    red:close()
    redis_error("pipeline: " .. (pipeline_err or "unknown"))
    return not FAIL_OPEN
  end
  release(red)

  local blocked = false
  if results[1] == 1 then
    blocked = false -- whitelisted, always wins
  elseif results[2] == 1 then
    blocked = true -- exact IP block
  elseif matcher then
    blocked = matcher:match(ip) == true -- range block (in-memory, no Redis)
  end

  local _, set_err, set_forcible = dict:set(cache_key, blocked and 1 or 0, CACHE_TTL)
  if set_err then
    ngx.log(ngx.ERR, "[netbouncer] failed to cache verdict for " .. ip .. ": " .. set_err)
  elseif set_forcible then
    ngx.log(ngx.WARN, "[netbouncer] 'lua_shared_dict bouncer_cache' might be too small - consider increasing its configured size (old entries were evicted while caching " .. ip .. ")")
  end

  return blocked
end


function _M.access()
  if not REDIS_HOST then
    return -- not configured in this environment: stay dormant
  end

  if not dict then
    ngx.log(ngx.ERR, "[netbouncer] lua_shared_dict bouncer_cache is not declared")
    return
  end

  local ip = ngx.var.remote_addr
  if not ip then
    return
  end

  poll_version()
  refresh_matcher()

  if is_blocked(ip) then
    ngx.log(ngx.WARN, "[netbouncer] blocked ", ip)
    ngx.header["X-Netbouncer-Block"] = "1"
    return ngx.exit(ngx.HTTP_FORBIDDEN)
  end
end


return _M
