-- NetBouncer ClickHouse schema — the canonical DDL (source of truth + full
-- history). deploy/clickhouse-init.sh applies it on first ClickHouse init,
-- substituting the database name.
-- Append-only: state changes are INSERTs, never UPDATEs. Current state is
-- always "the row with the latest created_at wins" (argMax), per table as
-- described below.
--
-- There are some settings around fsync that make these writes durable (fsync before insert returns)
--
-- One logical database per environment: the actual databases are
-- netbouncer_test / netbouncer_stage / netbouncer_prod, in a central ClickHouse, each
-- netbouncer-api instance's CLICKHOUSE_DSN pointing at its own. This file is
-- written against plain `netbouncer` as the reference name — substitute the
-- environment name when applying:
--
--   sed "s/netbouncer\b/netbouncer_${ENV}/g" netbouncer.sql | clickhouse-client --multiquery
CREATE DATABASE IF NOT EXISTS netbouncer; -- netbouncer_test, netbouncer_stage, netbouncer_prod

-- Blocklist history. Current state per IP = its row with the latest
-- created_at; that row alone decides (older rows whose windows still cover
-- now() are irrelevant). A manual unblock is therefore just a new row with
-- action = 'unblocked'.
-- Retention: the TTL drops whole quarter-partitions once every row in them
-- has expired (ttl_only_drop_parts), so rows live 2 years + up to 1 quarter.
-- Fully durable: a crash must not lose fresh block rows (an IP would silently
-- come back unblocked); at a few inserts per hour the per-part fsync is free.
--
-- Currently blocked IPs — pin each IP to its latest row, THEN filter:
--
--   SELECT *
--   FROM netbouncer.block_log
--   WHERE (ipv6, created_at) IN (
--       SELECT ipv6, max(created_at)
--       FROM netbouncer.block_log
--       GROUP BY ipv6
--   )
--     AND action = 'blocked'
--     AND now() BETWEEN block_from AND block_to
--
-- The inner select resolves each IP's latest row; only that row is checked
-- against the block window. Filtering the raw rows directly would resurrect
-- an IP whose latest row unblocked it while an older row's window still
-- covers now().
CREATE TABLE IF NOT EXISTS netbouncer.block_log
(
    `ipv6`       IPv6                    CODEC(LZ4),
    `action`     LowCardinality(String)  CODEC(LZ4), -- 'blocked' | 'unblocked'; later also 'challenged'
    `source`     LowCardinality(String)  CODEC(LZ4), -- 'scoring' | 'dashboard'
    `block_from` DateTime64(3)           CODEC(Delta, LZ4),
    `block_to`   DateTime64(3)           CODEC(Delta, LZ4),
    `reason`     String                  CODEC(LZ4), -- JSON: note + extra info
    `created_at` DateTime64(3) DEFAULT now64(3) CODEC(Delta, LZ4)
)
ENGINE = MergeTree()
PARTITION BY toStartOfQuarter(`created_at`)
ORDER BY (`ipv6`, `created_at`)
TTL toDateTime(`created_at`) + INTERVAL 2 YEAR -- toDateTime: TTL needs Date/DateTime, not DateTime64
SETTINGS
    ttl_only_drop_parts = 1,
    fsync_after_insert = 1,                    -- fsync every inserted part
    fsync_part_directory = 1,                  -- fsync part directory after part operations
    min_rows_to_fsync_after_merge = 1,         -- fsync merged parts too (0 would disable)
    min_compressed_bytes_to_fsync_after_merge = 1;

-- TODO reconciliation loop will consider whitelist
-- TODO dashboard manual blocks: at most 1 hour of block duration can be set

-- Allowlist history (takes precedence over blocklist). Same append-only,
-- latest-created_at-wins pattern; removal is a new row with deleted = true.
-- Fully durable: whitelist entries protect operator access (an entry lost to
-- a crash could lock the operator out), and the table is tiny — fsync per
-- insert/merge costs nothing here.
CREATE TABLE IF NOT EXISTS netbouncer.whitelist
(
    `ipv6`       IPv6                    CODEC(LZ4),
    `reason`     String                  CODEC(LZ4),
    `created_at` DateTime64(3) DEFAULT now64(3) CODEC(Delta, LZ4),
    `deleted`    Boolean  DEFAULT false  CODEC(LZ4)
)
ENGINE = MergeTree()
ORDER BY (`ipv6`, `created_at`)
SETTINGS
    fsync_after_insert = 1,                    -- fsync every inserted part
    fsync_part_directory = 1,                  -- fsync part directory after part operations
    min_rows_to_fsync_after_merge = 1,         -- fsync merged parts too (0 would disable)
    min_compressed_bytes_to_fsync_after_merge = 1;

-- Kill switch for automatic blocking (scoring / blacklist sources).
-- To update the flag: INSERT a new row — never ALTER UPDATE. All rows share
-- the empty sort key, so ReplacingMergeTree collapses the table to the single
-- latest row (highest changed_at) when parts merge. Dedup is eventual, so
-- never assume one row — read the current state with:
--
--   SELECT enabled FROM netbouncer.killswitch ORDER BY changed_at DESC LIMIT 1
--
-- An empty table (fresh deploy) yields no row — the application defines the
-- default in that case.
-- Lives in ClickHouse (not Redis) so LRU eviction can never silently re-arm
-- automatic blocking after an operator engaged the switch.
-- Fully durable (like allowlist): an engaged kill switch must survive a
-- crash — losing the row would silently re-arm automatic blocking.
CREATE TABLE IF NOT EXISTS netbouncer.killswitch
(
    `enabled`    Boolean                          CODEC(LZ4),
    `changed_at` DateTime64(3) DEFAULT now64(3)   CODEC(Delta, LZ4)
)
ENGINE = ReplacingMergeTree(`changed_at`)
ORDER BY tuple()
SETTINGS
    fsync_after_insert = 1,
    fsync_part_directory = 1,
    min_rows_to_fsync_after_merge = 1,
    min_compressed_bytes_to_fsync_after_merge = 1;

-- Blocked CIDR ranges (feed layer, e.g. Spamhaus DROP; exact IPs stay in
-- block_log). Same append-only, latest-created_at-wins pattern as whitelist:
-- removal is a new row with deleted = true; the history of a range = its
-- rows. `source` distinguishes feeds ('spamhaus_drop', kill-switch subject)
-- from future manual ranges; `reason` is JSON (e.g. {"sblid":"SBL256894",
-- "rir":"apnic"} — the SBL id explains WHY a visitor got a 403).
-- `cidr` is the canonical masked network address as produced by
-- model.NormalizeCIDR ("1.10.16.0/20", RFC 5952 for IPv6) — one spelling per
-- range, so the latest-row grouping works on the String key.
--
-- TTL: 1 year, dropped by whole quarter-partitions (ttl_only_drop_parts).
-- SAFE ONLY BECAUSE the feed sync re-asserts (re-inserts) every active
-- range's row when it grows older than ~90 days — without that, a range
-- sitting unchanged in the feed for over a year would silently unblock when
-- TTL ate its latest row. Do not raise the re-assert window near the TTL.
--
CREATE TABLE IF NOT EXISTS netbouncer.blocked_ranges
(
    `cidr`       String                  CODEC(LZ4),
    `source`     LowCardinality(String)  CODEC(LZ4),
    `reason`     String                  CODEC(ZSTD(1)),
    `created_at` DateTime64(3) DEFAULT now64(3) CODEC(Delta, LZ4),
    `deleted`    Boolean  DEFAULT false  CODEC(LZ4)
)
ENGINE = MergeTree()
PARTITION BY toStartOfQuarter(`created_at`)
ORDER BY (`created_at`, `cidr`)
TTL toDateTime(`created_at`) + INTERVAL 1 YEAR -- toDateTime: TTL needs Date/DateTime, not DateTime64
SETTINGS
    ttl_only_drop_parts = 1,
    fsync_after_insert = 1,                    -- fsync every inserted part
    fsync_part_directory = 1,                  -- fsync part directory after part operations
    min_rows_to_fsync_after_merge = 1,         -- fsync merged parts too (0 would disable)
    min_compressed_bytes_to_fsync_after_merge = 1;

-- Feed sync run log — one row per sync the API actually starts (ok / skipped
-- / error; a throttled 429 rejection never starts one). blocked_ranges records
-- only CHANGES, so a zero-diff run (feed unchanged since the last sync — the
-- common case for Spamhaus DROP) leaves no trace there; this table answers
-- "did the sync run today, and what did it see?" from ClickHouse alone.
-- status: 'ok' (snapshot applied; counts say what changed, possibly nothing),
-- 'skipped' (kill switch engaged, nothing written), 'error' (fetch/diff/insert
-- failed; error says why). records = ranges in the downloaded snapshot.
-- Pure observability, so unlike the state tables it is NOT fsynced — a row
-- lost to a crash costs nothing — and delisting/re-asserting does not apply
-- (rows are never superseded; each stands for its own attempt).
CREATE TABLE IF NOT EXISTS netbouncer.sync_runs
(
    `feed`        LowCardinality(String)  CODEC(LZ4),
    `status`      LowCardinality(String)  CODEC(LZ4), -- 'ok' | 'skipped' | 'error'
    `records`     UInt32                  CODEC(LZ4),
    `added`       UInt32                  CODEC(LZ4),
    `removed`     UInt32                  CODEC(LZ4),
    `refreshed`   UInt32                  CODEC(LZ4),
    `invalid`     UInt32                  CODEC(LZ4),
    `error`       String                  CODEC(ZSTD(1)),
    `duration_ms` UInt32                  CODEC(LZ4),
    `created_at`  DateTime64(3) DEFAULT now64(3) CODEC(Delta, LZ4)
)
ENGINE = MergeTree()
PARTITION BY toStartOfQuarter(`created_at`)
ORDER BY (`feed`, `created_at`)
TTL toDateTime(`created_at`) + INTERVAL 1 YEAR -- toDateTime: TTL needs Date/DateTime, not DateTime64
SETTINGS
    ttl_only_drop_parts = 1;
