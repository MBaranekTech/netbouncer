// Package chstore is the ClickHouse data access layer (source of truth +
// history). The schema is the canonical deploy/sql/netbouncer.sql, applied per
// environment database; table names are unqualified here and the DSN's
// database selects the environment.
//
// All tables are append-only: current state per IP is its row with the latest
// created_at — resolve the latest row first, THEN filter it (filtering raw
// rows would resurrect an IP whose latest row unblocked it while an older
// row's window still covers now).
package chstore

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"github.com/acme/netbouncer/api/internal/model"
)

// Store wraps a ClickHouse connection.
type Store struct {
	conn driver.Conn
}

// dt64 formats a DateTime64(3) value as a string. clickhouse-go's plain-query
// parameter binding truncates time.Time to whole seconds, which made two rows
// written within the same second tie on created_at and broke "latest row
// wins" (history order, GetBlock, LatestBlocks) — sub-second precision must
// be kept. Applies to every DateTime64(3) parameter.
func dt64(t time.Time) string { return t.UTC().Format("2006-01-02 15:04:05.000") }

// New opens and pings a ClickHouse connection from a DSN.
func New(ctx context.Context, dsn string) (*Store, error) {
	opts, err := clickhouse.ParseDSN(dsn)
	if err != nil {
		return nil, err
	}
	conn, err := clickhouse.Open(opts)
	if err != nil {
		return nil, err
	}
	if err := conn.Ping(ctx); err != nil {
		return nil, err
	}
	return &Store{conn: conn}, nil
}

// Ping checks connectivity.
func (s *Store) Ping(ctx context.Context) error { return s.conn.Ping(ctx) }

// clickHouseUnknownTable is ClickHouse's UNKNOWN_TABLE error code.
const clickHouseUnknownTable = 60

// IsUnknownTable reports whether err is ClickHouse complaining that a table
// does not exist. Callers use it to degrade gracefully when an image is
// deployed ahead of its schema migration (the canonical DDL in deploy/sql is
// applied out of band).
func IsUnknownTable(err error) bool {
	var ex *clickhouse.Exception
	return errors.As(err, &ex) && ex.Code == clickHouseUnknownTable
}

// Close releases the connection.
func (s *Store) Close() error { return s.conn.Close() }

// --- block_log -------------------------------------------------------------

// InsertBlock appends one block_log row.
func (s *Store) InsertBlock(ctx context.Context, e model.BlockEntry) error {
	reason, err := marshalReason(e.Reason)
	if err != nil {
		return err
	}
	return s.conn.Exec(ctx, `INSERT INTO block_log
		(ipv6, action, source, block_from, block_to, reason, created_at)
		VALUES (toIPv6(?), ?, ?, ?, ?, ?, ?)`,
		e.Value, string(e.Action), string(e.Source),
		dt64(e.BlockFrom), dt64(e.BlockTo), reason, dt64(e.CreatedAt))
}

const blockCols = "toString(ipv6) AS ip, action, source, block_from, block_to, reason, created_at"

// scanBlockRows reads rows produced by a blockCols select.
func scanBlockRows(rows driver.Rows) ([]model.BlockEntry, error) {
	now := time.Now()
	var out []model.BlockEntry
	for rows.Next() {
		var (
			e      model.BlockEntry
			ip     string
			action string
			source string
			reason string
		)
		if err := rows.Scan(&ip, &action, &source, &e.BlockFrom, &e.BlockTo, &reason, &e.CreatedAt); err != nil {
			return nil, err
		}
		// The IPv6 column returns v4-mapped addresses (::ffff:1.2.3.4) for
		// IPv4; normalize back to the canonical (edge-comparable) form.
		if norm, err := model.NormalizeIP(ip); err == nil {
			ip = norm
		}
		e.Value = ip
		e.Action = model.Action(action)
		e.Source = model.Source(source)
		e.Reason = unmarshalReason(reason)
		e.Active = e.ActiveAt(now)
		out = append(out, e)
	}
	return out, rows.Err()
}

// LatestBlocks returns each IP's latest block_log row (its current state),
// including unblocked/expired ones, newest change first. Callers filter as
// needed. The ORDER BY matters: without it ClickHouse returns rows in
// whatever order the parts were read, so every call (and every dashboard
// refresh) would shuffle the list.
func (s *Store) LatestBlocks(ctx context.Context) ([]model.BlockEntry, error) {
	rows, err := s.conn.Query(ctx, `
		SELECT `+blockCols+`
		FROM block_log
		WHERE (ipv6, created_at) IN (
		    SELECT ipv6, max(created_at)
		    FROM block_log
		    GROUP BY ipv6
		)
		ORDER BY created_at DESC, ipv6`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return scanBlockRows(rows)
}

// ActiveBlocks returns currently-enforceable blocks — each IP's latest row
// where action is "blocked" and the window covers now.
func (s *Store) ActiveBlocks(ctx context.Context) ([]model.BlockEntry, error) {
	all, err := s.LatestBlocks(ctx)
	if err != nil {
		return nil, err
	}
	out := all[:0]
	for _, e := range all {
		if e.Active {
			out = append(out, e)
		}
	}
	return out, nil
}

// History returns every block_log row for one IP, oldest first. Active is
// meaningful only on the IP's latest row — superseded rows are reported with
// active=false even when their window still covers now (only the latest row
// decides enforcement, and a dashboard rendering history must not suggest
// otherwise).
func (s *Store) History(ctx context.Context, ip string) ([]model.BlockEntry, error) {
	rows, err := s.conn.Query(ctx, `
		SELECT `+blockCols+`
		FROM block_log
		WHERE ipv6 = toIPv6(?)
		ORDER BY created_at ASC`, ip)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	entries, err := scanBlockRows(rows)
	if err != nil {
		return nil, err
	}
	for i := range entries[:max(len(entries)-1, 0)] {
		entries[i].Active = false
	}
	return entries, nil
}

// GetBlock returns an IP's latest row (its current state), or (zero, false)
// if the IP has no history.
func (s *Store) GetBlock(ctx context.Context, ip string) (model.BlockEntry, bool, error) {
	rows, err := s.conn.Query(ctx, `
		SELECT `+blockCols+`
		FROM block_log
		WHERE ipv6 = toIPv6(?)
		ORDER BY created_at DESC
		LIMIT 1`, ip)
	if err != nil {
		return model.BlockEntry{}, false, err
	}
	defer func() { _ = rows.Close() }()
	entries, err := scanBlockRows(rows)
	if err != nil || len(entries) == 0 {
		return model.BlockEntry{}, false, err
	}
	return entries[0], true, nil
}

// --- blocked_ranges ----------------------------------------------------------

// InsertRanges appends blocked_ranges rows in one batch (feed snapshots write
// hundreds of rows at once; the initial DROP import is ~1700). The columnar
// batch API keeps DateTime64(3) sub-second precision, so dt64 is not needed
// here — that workaround applies to plain-query parameter binding only.
func (s *Store) InsertRanges(ctx context.Context, entries []model.RangeEntry) error {
	if len(entries) == 0 {
		return nil
	}
	batch, err := s.conn.PrepareBatch(ctx, `INSERT INTO blocked_ranges (cidr, source, reason, created_at, deleted)`)
	if err != nil {
		return err
	}
	for _, e := range entries {
		reason, err := marshalReason(e.Reason)
		if err != nil {
			return err
		}
		if err := batch.Append(e.CIDR, string(e.Source), reason, e.CreatedAt, e.Deleted); err != nil {
			return err
		}
	}
	return batch.Send()
}

// scanRangeRows reads rows produced by a blocked_ranges select.
func scanRangeRows(rows driver.Rows) ([]model.RangeEntry, error) {
	var out []model.RangeEntry
	for rows.Next() {
		var (
			e      model.RangeEntry
			source string
			reason string
		)
		if err := rows.Scan(&e.CIDR, &source, &reason, &e.CreatedAt, &e.Deleted); err != nil {
			return nil, err
		}
		e.Source = model.Source(source)
		e.Reason = unmarshalReason(reason)
		e.Active = !e.Deleted
		out = append(out, e)
	}
	return out, rows.Err()
}

// LatestRanges returns each range's latest blocked_ranges row (its current
// state), including delisted ones, newest change first (same deterministic
// ordering rationale as LatestBlocks). Callers filter as needed.
func (s *Store) LatestRanges(ctx context.Context) ([]model.RangeEntry, error) {
	rows, err := s.conn.Query(ctx, `
		SELECT cidr, source, reason, created_at, deleted
		FROM blocked_ranges
		WHERE (cidr, created_at) IN (
		    SELECT cidr, max(created_at)
		    FROM blocked_ranges
		    GROUP BY cidr
		)
		ORDER BY created_at DESC, cidr`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return scanRangeRows(rows)
}

// ActiveRanges returns currently-enforceable ranges — each range's latest row
// where deleted is false.
func (s *Store) ActiveRanges(ctx context.Context) ([]model.RangeEntry, error) {
	all, err := s.LatestRanges(ctx)
	if err != nil {
		return nil, err
	}
	out := all[:0]
	for _, e := range all {
		if e.Active {
			out = append(out, e)
		}
	}
	return out, nil
}

// RangeHistory returns every blocked_ranges row for one range, oldest first.
// Active is meaningful only on the latest row — superseded rows are reported
// with active=false.
func (s *Store) RangeHistory(ctx context.Context, cidr string) ([]model.RangeEntry, error) {
	rows, err := s.conn.Query(ctx, `
		SELECT cidr, source, reason, created_at, deleted
		FROM blocked_ranges
		WHERE cidr = ?
		ORDER BY created_at ASC`, cidr)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	entries, err := scanRangeRows(rows)
	if err != nil {
		return nil, err
	}
	for i := range entries[:max(len(entries)-1, 0)] {
		entries[i].Active = false
	}
	return entries, nil
}

// --- sync_runs -----------------------------------------------------------------

// InsertSyncRun appends one sync_runs row — the record of a single feed-sync
// attempt (ok / skipped / error alike). Callers treat a failure here as
// non-fatal: the run record must not fail a sync that already succeeded, and
// IsUnknownTable lets them degrade when the image runs ahead of the schema
// migration.
func (s *Store) InsertSyncRun(ctx context.Context, r model.SyncRun) error {
	return s.conn.Exec(ctx, `INSERT INTO sync_runs
		(feed, status, records, added, removed, refreshed, invalid, error, duration_ms, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.Feed, string(r.Status), uint32(r.Records), uint32(r.Added), uint32(r.Removed),
		uint32(r.Refreshed), uint32(r.Invalid), r.Error,
		uint32(r.Duration.Milliseconds()), dt64(r.CreatedAt))
}

// --- whitelist ---------------------------------------------------------------

// InsertWhitelist appends one whitelist row (deleted = true records a removal).
func (s *Store) InsertWhitelist(ctx context.Context, e model.WhitelistEntry) error {
	reason, err := marshalReason(e.Reason)
	if err != nil {
		return err
	}
	return s.conn.Exec(ctx, `INSERT INTO whitelist (ipv6, reason, created_at, deleted)
		VALUES (toIPv6(?), ?, ?, ?)`,
		e.Value, reason, dt64(e.CreatedAt), e.Deleted)
}

// ActiveWhitelist returns the IPs whose latest whitelist row is not deleted,
// newest first (same deterministic ordering rationale as LatestBlocks).
func (s *Store) ActiveWhitelist(ctx context.Context) ([]model.WhitelistEntry, error) {
	rows, err := s.conn.Query(ctx, `
		SELECT toString(ipv6) AS ip, reason, created_at, deleted
		FROM whitelist
		WHERE (ipv6, created_at) IN (
		    SELECT ipv6, max(created_at)
		    FROM whitelist
		    GROUP BY ipv6
		)
		ORDER BY created_at DESC, ipv6`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []model.WhitelistEntry
	for rows.Next() {
		var (
			e      model.WhitelistEntry
			ip     string
			reason string
		)
		if err := rows.Scan(&ip, &reason, &e.CreatedAt, &e.Deleted); err != nil {
			return nil, err
		}
		if e.Deleted {
			continue
		}
		if norm, err := model.NormalizeIP(ip); err == nil {
			ip = norm
		}
		e.Value = ip
		e.Reason = unmarshalReason(reason)
		out = append(out, e)
	}
	return out, rows.Err()
}

// --- killswitch --------------------------------------------------------------

// GetKillSwitch returns the current kill-switch state. An empty table (fresh
// deploy) reads as disabled — the DDL leaves the default to the application.
func (s *Store) GetKillSwitch(ctx context.Context) (model.KillSwitch, error) {
	rows, err := s.conn.Query(ctx, `
		SELECT enabled, changed_at
		FROM killswitch
		ORDER BY changed_at DESC
		LIMIT 1`)
	if err != nil {
		return model.KillSwitch{}, err
	}
	defer func() { _ = rows.Close() }()

	var ks model.KillSwitch
	if rows.Next() {
		if err := rows.Scan(&ks.Enabled, &ks.ChangedAt); err != nil {
			return model.KillSwitch{}, err
		}
	}
	return ks, rows.Err()
}

// SetKillSwitch appends a new kill-switch state row (never ALTER UPDATE —
// ReplacingMergeTree collapses to the latest row on merge).
func (s *Store) SetKillSwitch(ctx context.Context, ks model.KillSwitch) error {
	return s.conn.Exec(ctx, `INSERT INTO killswitch (enabled, changed_at) VALUES (?, ?)`,
		ks.Enabled, dt64(ks.ChangedAt))
}

// --- helpers -----------------------------------------------------------------

func marshalReason(r map[string]any) (string, error) {
	if len(r) == 0 {
		return "{}", nil
	}
	b, err := json.Marshal(r)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func unmarshalReason(s string) map[string]any {
	if s == "" {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		return map[string]any{"_raw": s}
	}
	return m
}
