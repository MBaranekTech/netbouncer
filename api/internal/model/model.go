// Package model holds the core domain types shared across the NetBouncer API.
//
// The API is environment-blind: each environment (test/stage/prod) runs its own
// instance pointed at its own ClickHouse database and local Redis, so no type
// here carries environment information.
//
// The schema source of truth is the canonical DDL in
// deploy/sql/netbouncer.sql. All tables are append-only histories:
// state changes are INSERTs and the row with the latest created_at wins —
// block_log carries the blocklist (unblock = new row with action "unblocked"),
// whitelist carries the whitelist (removal = new row with deleted = true).
package model

import (
	"fmt"
	"net"
	"net/netip"
	"time"
)

// Action is the state recorded by a block_log row. The edge enforces only
// ActionBlocked; ActionUnblocked records an unblock. ("challenged" joins once
// the edge supports it — see the DDL comment.)
type Action string

const (
	ActionBlocked   Action = "blocked"
	ActionUnblocked Action = "unblocked"
)

// ValidForUpsert reports whether a client may request this action when
// creating a block. Unblocking goes through DELETE /v1/blocks/{value}, never
// through an upsert.
func (a Action) ValidForUpsert() bool { return a == ActionBlocked }

// Source records who created the row.
type Source string

const (
	SourceDashboard    Source = "dashboard"     // manual, via the dashboard UI
	SourceScoring      Source = "scoring"       // automatic, from the scoring engine
	SourceSpamhausDrop Source = "spamhaus_drop" // automatic, Spamhaus DROP feed (blocked_ranges only)
)

// Valid guards client-supplied block upserts. SourceSpamhausDrop is not
// accepted here — feed rows are written only by the in-process feed syncer,
// never by API clients.
func (s Source) Valid() bool { return s == SourceDashboard || s == SourceScoring }

// Automatic reports whether the source is subject to the kill switch
// (everything except manual dashboard writes).
func (s Source) Automatic() bool { return s != SourceDashboard }

// Decision is the effective outcome for a concrete IP (allow wins over block).
type Decision string

const (
	DecisionAllow Decision = "allow"
	DecisionBlock Decision = "block"
	DecisionNone  Decision = "none"
)

// BlockEntry is one block_log row — a single historical record, or, when
// returned from list/get endpoints, an IP's latest row (its current state).
type BlockEntry struct {
	Value     string         `json:"value"`
	Action    Action         `json:"action"`
	Source    Source         `json:"source"`
	BlockFrom time.Time      `json:"block_from"`
	BlockTo   time.Time      `json:"block_to"`
	Reason    map[string]any `json:"reason,omitempty"`
	CreatedAt time.Time      `json:"created_at"`
	Active    bool           `json:"active"`
}

// ActiveAt reports whether this row — as an IP's latest row — means the IP is
// blocked at t. Only the latest row counts: an older row whose window still
// covers t must never resurrect an IP whose latest row unblocked it.
func (e BlockEntry) ActiveAt(t time.Time) bool {
	return e.Action == ActionBlocked && !t.Before(e.BlockFrom) && !t.After(e.BlockTo)
}

// BlockUpsert is the request body for creating a block.
type BlockUpsert struct {
	Value     string         `json:"value"`
	Action    Action         `json:"action"` // optional; defaults to "blocked"
	Source    Source         `json:"source"`
	BlockFrom *time.Time     `json:"block_from"`
	BlockTo   *time.Time     `json:"block_to"`
	Reason    map[string]any `json:"reason"`
}

// RangeEntry is one blocked_ranges row — a CIDR range blocked by a feed (or,
// when returned from list endpoints, a range's latest row = its current
// state). Same append-only pattern as whitelist: removal is a new row with
// Deleted = true.
type RangeEntry struct {
	CIDR      string         `json:"cidr"`
	Source    Source         `json:"source"`
	Reason    map[string]any `json:"reason,omitempty"`
	CreatedAt time.Time      `json:"created_at"`
	Deleted   bool           `json:"deleted"`
	Active    bool           `json:"active"` // derived: latest row and not deleted
}

// RangeUpsert is one desired range — from a feed snapshot (input to
// SyncRanges) or from the dashboard (POST /v1/ranges body, hence the tags).
type RangeUpsert struct {
	CIDR   string         `json:"cidr"`
	Reason map[string]any `json:"reason"`
}

// SyncRunStatus classifies one feed-sync attempt in sync_runs.
type SyncRunStatus string

const (
	SyncRunOK      SyncRunStatus = "ok"      // snapshot applied; the counts say what changed (possibly nothing)
	SyncRunSkipped SyncRunStatus = "skipped" // kill switch engaged, nothing written
	SyncRunError   SyncRunStatus = "error"   // fetch/diff/insert failed; Error says why
)

// SyncRun is one sync_runs row — the record of a single feed-sync attempt.
// Written for every attempt, including zero-diff runs that append nothing to
// blocked_ranges, so "did the sync run today?" is answerable from ClickHouse
// alone rather than from pod logs or Job status.
type SyncRun struct {
	Feed      string        `json:"feed"`
	Status    SyncRunStatus `json:"status"`
	Records   int           `json:"records"` // ranges in the downloaded snapshot (0 when the fetch failed)
	Added     int           `json:"added"`
	Removed   int           `json:"removed"`
	Refreshed int           `json:"refreshed"`
	Invalid   int           `json:"invalid"`
	Error     string        `json:"error,omitempty"`
	Duration  time.Duration `json:"-"` // stored as duration_ms
	CreatedAt time.Time     `json:"created_at"`
}

// WhitelistEntry is one whitelist row; for an IP's latest row, Deleted decides
// whether the whitelist entry applies.
type WhitelistEntry struct {
	Value     string         `json:"value"`
	Reason    map[string]any `json:"reason,omitempty"`
	CreatedAt time.Time      `json:"created_at"`
	Deleted   bool           `json:"deleted"`
}

// WhitelistUpsert is the request body for adding a whitelist entry.
type WhitelistUpsert struct {
	Value  string         `json:"value"`
	Reason map[string]any `json:"reason"`
}

// KillSwitch mirrors the killswitch table: enabled + changed_at, nothing else —
// the append-only rows themselves are the history. An empty table (fresh
// deploy) reads as disabled.
type KillSwitch struct {
	Enabled   bool      `json:"enabled"`
	ChangedAt time.Time `json:"changed_at"`
}

// IPStatus is the effective decision for a concrete IP. MatchedRule is set
// when an exact block_log row matched, MatchedRange when a blocked_ranges CIDR
// contains the IP (exact rows win; whitelist beats both).
type IPStatus struct {
	IP           string      `json:"ip"`
	Decision     Decision    `json:"decision"`
	MatchedRule  *BlockEntry `json:"matched_rule,omitempty"`
	MatchedRange *RangeEntry `json:"matched_range,omitempty"`
}

// NormalizeIP validates value and returns its canonical text form: dotted quad
// for IPv4 — including IPv4-mapped IPv6 (::ffff:1.2.3.4) as returned by
// ClickHouse's IPv6 column — and RFC 5952 for IPv6. The edge compares
// ngx.var.remote_addr strings against Redis set members, so the canonical form
// must match what nginx reports.
func NormalizeIP(value string) (string, error) {
	ip := net.ParseIP(value)
	if ip == nil {
		return "", fmt.Errorf("invalid IP %q", value)
	}
	if v4 := ip.To4(); v4 != nil {
		return v4.String(), nil
	}
	return ip.String(), nil
}

// NormalizeCIDR validates a CIDR range and returns its canonical text form:
// the masked network address (host bits cleared) in dotted quad for IPv4 —
// including IPv4-mapped IPv6 prefixes (::ffff:1.2.3.0/120 → 1.2.3.0/24) — and
// RFC 5952 for IPv6. Plain IPs without a prefix length are rejected; exact IPs
// belong to block_log, ranges to blocked_ranges.
func NormalizeCIDR(value string) (string, error) {
	p, err := netip.ParsePrefix(value)
	if err != nil {
		return "", fmt.Errorf("invalid CIDR %q", value)
	}
	p = p.Masked()
	if p.Addr().Is4In6() && p.Bits() >= 96 {
		p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96).Masked()
	}
	return p.String(), nil
}
