// Package service holds the business logic: it is the single writer to
// ClickHouse and keeps Redis in sync (fast path), while the reconciler is the
// backstop. There is no separate audit log — the append-only block_log /
// whitelist / killswitch tables ARE the manipulation history.
package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"strings"
	"time"

	"github.com/acme/netbouncer/api/internal/model"
	"github.com/acme/netbouncer/api/internal/store/chstore"
	"github.com/acme/netbouncer/api/internal/store/redisstore"
)

// Service wires the two stores together.
type Service struct {
	ch  *chstore.Store
	rd  *redisstore.Store
	log *slog.Logger
}

// New builds a Service.
func New(ch *chstore.Store, rd *redisstore.Store, log *slog.Logger) *Service {
	return &Service{ch: ch, rd: rd, log: log}
}

// ErrNotFound is returned when a block/whitelist value does not exist.
var ErrNotFound = errors.New("not found")

// ErrBadInput marks client-side validation failures (HTTP 400).
var ErrBadInput = errors.New("bad input")

// normalizeIP wraps model.NormalizeIP failures as ErrBadInput.
func normalizeIP(value string) (string, error) {
	ip, err := model.NormalizeIP(value)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrBadInput, err)
	}
	return ip, nil
}

// ErrKillSwitchEngaged rejects automatic (non-dashboard) block writes while
// the kill switch is on.
var ErrKillSwitchEngaged = errors.New("kill switch engaged: automatic blocking is disabled")

// ErrImplausibleSnapshot rejects a feed snapshot that fails the plausibility
// guards (over-broad range, mass delist) — see the constants below.
var ErrImplausibleSnapshot = errors.New("implausible feed snapshot")

// UpsertBlock validates, appends the block row to ClickHouse, then projects
// the change into Redis (fast path). actor is the calling service label.
func (s *Service) UpsertBlock(ctx context.Context, in model.BlockUpsert, actor string) (model.BlockEntry, error) {
	if in.Source.Automatic() {
		ks, err := s.ch.GetKillSwitch(ctx)
		if err != nil {
			return model.BlockEntry{}, fmt.Errorf("kill-switch check: %w", err)
		}
		if ks.Enabled {
			return model.BlockEntry{}, ErrKillSwitchEngaged
		}
	}
	return s.upsertBlock(ctx, in, actor)
}

// upsertBlock is UpsertBlock without the kill-switch check (bulk checks once).
func (s *Service) upsertBlock(ctx context.Context, in model.BlockUpsert, actor string) (model.BlockEntry, error) {
	if in.Action == "" {
		in.Action = model.ActionBlocked
	}
	if !in.Action.ValidForUpsert() {
		return model.BlockEntry{}, fmt.Errorf("%w: invalid action %q (unblocking goes through DELETE)", ErrBadInput, in.Action)
	}
	if !in.Source.Valid() {
		return model.BlockEntry{}, fmt.Errorf("%w: invalid source %q", ErrBadInput, in.Source)
	}
	value, err := normalizeIP(in.Value)
	if err != nil {
		return model.BlockEntry{}, err
	}

	now := time.Now()
	from := now
	if in.BlockFrom != nil {
		from = *in.BlockFrom
	}
	// TODO(DDL): dashboard manual blocks may get a 1-hour duration cap.
	to := now.Add(24 * time.Hour)
	if in.BlockTo != nil {
		to = *in.BlockTo
	}
	if to.Before(from) {
		return model.BlockEntry{}, fmt.Errorf("%w: block_to is before block_from", ErrBadInput)
	}

	entry := model.BlockEntry{
		Value:     value,
		Action:    in.Action,
		Source:    in.Source,
		BlockFrom: from,
		BlockTo:   to,
		Reason:    in.Reason,
		CreatedAt: now,
	}
	entry.Active = entry.ActiveAt(now)

	if err := s.ch.InsertBlock(ctx, entry); err != nil {
		return model.BlockEntry{}, fmt.Errorf("clickhouse insert: %w", err)
	}
	s.log.Info("block upserted", "value", entry.Value, "source", entry.Source, "actor", actor)

	// Fast path: keep Redis consistent immediately (reconciler is the backstop).
	if entry.Active {
		if _, err := s.rd.ApplyDiff(ctx, map[string]redisstore.SetDiff{
			redisstore.KeyBlockedIPs: {Add: []string{entry.Value}},
		}); err != nil {
			s.log.Warn("redis fast-path failed; reconciler will fix", "value", entry.Value, "err", err)
		}
	} else if _, err := s.rd.ApplyDiff(ctx, map[string]redisstore.SetDiff{
		redisstore.KeyBlockedIPs: {Rem: []string{entry.Value}},
	}); err != nil {
		s.log.Warn("redis fast-path remove failed; reconciler will fix", "value", entry.Value, "err", err)
	}

	return entry, nil
}

// BulkResult summarizes a bulk upsert.
type BulkResult struct {
	Accepted int             `json:"accepted"`
	Rejected int             `json:"rejected"`
	Errors   []BulkItemError `json:"errors,omitempty"`
}

// BulkItemError reports a single failed item.
type BulkItemError struct {
	Value string `json:"value"`
	Error string `json:"error"`
}

// BulkUpsertBlocks upserts many blocks (used by scoring).
func (s *Service) BulkUpsertBlocks(ctx context.Context, items []model.BlockUpsert, actor string) BulkResult {
	var res BulkResult
	// Check the kill switch once for the whole batch instead of per item.
	ks, ksErr := s.ch.GetKillSwitch(ctx)
	for _, it := range items {
		if it.Source.Automatic() {
			if ksErr != nil {
				res.Rejected++
				res.Errors = append(res.Errors, BulkItemError{Value: it.Value, Error: "kill-switch check: " + ksErr.Error()})
				continue
			}
			if ks.Enabled {
				res.Rejected++
				res.Errors = append(res.Errors, BulkItemError{Value: it.Value, Error: ErrKillSwitchEngaged.Error()})
				continue
			}
		}
		if _, err := s.upsertBlock(ctx, it, actor); err != nil {
			res.Rejected++
			res.Errors = append(res.Errors, BulkItemError{Value: it.Value, Error: err.Error()})
			continue
		}
		res.Accepted++
	}
	return res
}

// DeleteBlock records an unblock — a new block_log row with action
// "unblocked" — and removes the IP from Redis.
func (s *Service) DeleteBlock(ctx context.Context, value, reason, actor string) error {
	ip, err := normalizeIP(value)
	if err != nil {
		return err
	}
	cur, ok, err := s.ch.GetBlock(ctx, ip)
	if err != nil {
		return err
	}
	if !ok || cur.Action == model.ActionUnblocked {
		return ErrNotFound
	}
	now := time.Now()
	row := model.BlockEntry{
		Value:  ip,
		Action: model.ActionUnblocked,
		Source: cur.Source,
		// The window is irrelevant for an unblock row; keep the original one
		// so history reads naturally.
		BlockFrom: cur.BlockFrom,
		BlockTo:   cur.BlockTo,
		Reason:    cur.Reason,
		CreatedAt: now,
	}
	if reason != "" {
		if row.Reason == nil {
			row.Reason = map[string]any{}
		}
		row.Reason["unblock_reason"] = reason
	}
	if err := s.ch.InsertBlock(ctx, row); err != nil {
		return err
	}
	s.log.Info("block removed", "value", ip, "actor", actor)

	if _, err := s.rd.ApplyDiff(ctx, map[string]redisstore.SetDiff{
		redisstore.KeyBlockedIPs: {Rem: []string{ip}},
	}); err != nil {
		s.log.Warn("redis fast-path remove failed; reconciler will fix", "value", ip, "err", err)
	}
	return nil
}

// ListBlocks returns current-state rows (each IP's latest), filtered and
// paginated in memory.
// TODO: push filters/pagination into ClickHouse for large datasets.
func (s *Service) ListBlocks(ctx context.Context, f ListFilter) ([]model.BlockEntry, int, error) {
	all, err := s.ch.LatestBlocks(ctx)
	if err != nil {
		return nil, 0, err
	}
	filtered := all[:0]
	for _, e := range all {
		if f.Source != "" && e.Source != model.Source(f.Source) {
			continue
		}
		if f.Action != "" && e.Action != model.Action(f.Action) {
			continue
		}
		if f.ActiveOnly && !e.Active {
			continue
		}
		if f.Query != "" && !strings.Contains(e.Value, f.Query) {
			continue
		}
		filtered = append(filtered, e)
	}
	total := len(filtered)
	return paginate(filtered, f.Offset, f.Limit), total, nil
}

// ListFilter carries GET /v1/blocks query parameters.
type ListFilter struct {
	Source     string
	Action     string
	ActiveOnly bool
	Query      string
	Limit      int
	Offset     int
}

// GetBlock returns an IP's current state (its latest row).
func (s *Service) GetBlock(ctx context.Context, value string) (model.BlockEntry, error) {
	ip, err := normalizeIP(value)
	if err != nil {
		return model.BlockEntry{}, err
	}
	e, ok, err := s.ch.GetBlock(ctx, ip)
	if err != nil {
		return model.BlockEntry{}, err
	}
	if !ok {
		return model.BlockEntry{}, ErrNotFound
	}
	return e, nil
}

// BlockHistory returns all rows for an IP, oldest first.
func (s *Service) BlockHistory(ctx context.Context, value string) ([]model.BlockEntry, error) {
	ip, err := normalizeIP(value)
	if err != nil {
		return nil, err
	}
	return s.ch.History(ctx, ip)
}

// IPStatus computes the effective decision for a concrete IP
// (whitelist > block > none).
func (s *Service) IPStatus(ctx context.Context, ipStr string) (model.IPStatus, error) {
	ip, err := normalizeIP(ipStr)
	if err != nil {
		return model.IPStatus{}, err
	}
	status := model.IPStatus{IP: ip, Decision: model.DecisionNone}

	whitelist, err := s.ch.ActiveWhitelist(ctx)
	if err != nil {
		return status, err
	}
	for _, w := range whitelist {
		if w.Value == ip {
			status.Decision = model.DecisionAllow
			return status, nil
		}
	}

	blocks, err := s.ch.ActiveBlocks(ctx)
	if err != nil {
		return status, err
	}
	ks, err := s.ch.GetKillSwitch(ctx)
	if err != nil {
		return status, err
	}
	for i := range blocks {
		b := blocks[i]
		// Kill switch engaged: automatic blocks are not enforced at the edge.
		if ks.Enabled && b.Source.Automatic() {
			continue
		}
		if b.Value == ip {
			status.Decision = model.DecisionBlock
			status.MatchedRule = &b
			break
		}
	}

	// No exact row matched — check the blocked CIDR ranges. A whitelist entry
	// (handled above) is the escape hatch for an IP caught inside a feed range.
	if status.Decision == model.DecisionNone {
		ranges, err := s.ch.ActiveRanges(ctx)
		if err != nil {
			return status, err
		}
		if addr, perr := netip.ParseAddr(ip); perr == nil {
			if m := matchRange(addr, ranges, ks.Enabled); m != nil {
				status.Decision = model.DecisionBlock
				status.MatchedRange = m
			}
		}
	}
	return status, nil
}

// matchRange returns the active range containing ip (longest prefix wins), or
// nil. With the kill switch on, automatic (non-dashboard) ranges are skipped —
// the edge does not enforce them either.
func matchRange(ip netip.Addr, ranges []model.RangeEntry, killSwitchOn bool) *model.RangeEntry {
	ip = ip.Unmap()
	var (
		best     *model.RangeEntry
		bestBits = -1
	)
	for i := range ranges {
		r := &ranges[i]
		if killSwitchOn && r.Source.Automatic() {
			continue
		}
		p, err := netip.ParsePrefix(r.CIDR)
		if err != nil {
			continue
		}
		if p.Contains(ip) && p.Bits() > bestBits {
			best, bestBits = r, p.Bits()
		}
	}
	return best
}

// RangeSyncResult summarizes one feed snapshot application (returned by the
// synchronous POST /v1/feeds/{feed}/sync so the driving CronJob sees what
// happened).
type RangeSyncResult struct {
	Added     int  `json:"added"`     // newly blocked ranges
	Removed   int  `json:"removed"`   // delisted ranges (deleted=true rows)
	Refreshed int  `json:"refreshed"` // reason changed, membership unchanged
	Invalid   int  `json:"invalid"`   // snapshot entries that failed CIDR validation
	Skipped   bool `json:"skipped"`   // kill switch engaged — nothing was written
}

// SyncRanges applies a full feed snapshot to blocked_ranges: ranges missing
// from the store are blocked, stored ranges missing from the snapshot are
// delisted (deleted=true rows), reason changes are re-recorded. Only ranges
// of the given source are touched. With the kill switch engaged the sync is
// skipped entirely — the stored state stays put and the reconciler already
// keeps automatic sources out of Redis.
func (s *Service) SyncRanges(ctx context.Context, source model.Source, items []model.RangeUpsert, actor string) (RangeSyncResult, error) {
	var res RangeSyncResult
	if source.Automatic() {
		ks, err := s.ch.GetKillSwitch(ctx)
		if err != nil {
			return res, fmt.Errorf("kill-switch check: %w", err)
		}
		if ks.Enabled {
			res.Skipped = true
			return res, nil
		}
	}

	desired := make(map[string]map[string]any, len(items))
	for _, it := range items {
		cidr, err := model.NormalizeCIDR(it.CIDR)
		if err != nil {
			res.Invalid++
			s.log.Warn("feed range invalid, skipping", "cidr", it.CIDR, "err", err)
			continue
		}
		if err := checkFeedPrefix(cidr); err != nil {
			// Too broad to ever be an accident — refuse the whole snapshot
			// rather than silently dropping the entry.
			return res, err
		}
		if prev, dup := desired[cidr]; dup {
			// The feed can list one range twice (different SBL ids). Keep the
			// lower id so the stored reason does not flip — and cause a
			// "refreshed" row on every sync — when the feed reorders the lines.
			if reasonLess(prev, it.Reason) {
				continue
			}
		}
		desired[cidr] = it.Reason
	}
	// An all-invalid snapshot is a broken feed, not a delist-everything order.
	if len(desired) == 0 {
		return res, fmt.Errorf("no valid ranges in snapshot (%d invalid)", res.Invalid)
	}

	all, err := s.ch.ActiveRanges(ctx)
	if err != nil {
		return res, err
	}
	active := all[:0]
	for _, e := range all {
		if e.Source == source {
			active = append(active, e)
		}
	}

	rows, add, rem := planRangeSync(time.Now(), source, desired, active)
	res.Added, res.Removed = len(add), len(rem)
	res.Refreshed = len(rows) - len(add) - len(rem)
	if len(active) >= minRangesForRatioGuard && float64(len(rem))/float64(len(active)) > maxDelistRatio {
		return RangeSyncResult{}, fmt.Errorf("%w: snapshot would delist %d of %d ranges (>%.0f%%)",
			ErrImplausibleSnapshot, len(rem), len(active), maxDelistRatio*100)
	}
	if len(rows) == 0 {
		return res, nil
	}

	if err := s.ch.InsertRanges(ctx, rows); err != nil {
		return res, fmt.Errorf("clickhouse insert: %w", err)
	}
	s.log.Info("ranges synced", "source", source,
		"added", res.Added, "removed", res.Removed, "refreshed", res.Refreshed,
		"invalid", res.Invalid, "actor", actor)

	// Fast path: keep Redis consistent immediately (reconciler is the backstop).
	// Re-check the kill switch first — it may have been engaged during the
	// download, and pushing automatic ranges to the edge after that would
	// defeat the emergency brake until the next reconcile.
	if len(add)+len(rem) > 0 {
		if ks, err := s.ch.GetKillSwitch(ctx); err == nil && ks.Enabled && source.Automatic() {
			s.log.Info("kill switch engaged during sync; leaving Redis to the reconciler", "source", source)
			return res, nil
		}
		if _, err := s.rd.ApplyDiff(ctx, map[string]redisstore.SetDiff{
			redisstore.KeyBlockedRanges: {Add: add, Rem: rem},
		}); err != nil {
			s.log.Warn("redis ranges fast-path failed; reconciler will fix", "err", err)
		}
	}
	return res, nil
}

// RecordSyncRun appends the sync_runs row for one feed-sync attempt — ok,
// skipped and error alike — so a zero-diff sync still leaves a trace in
// ClickHouse (blocked_ranges only records changes).
func (s *Service) RecordSyncRun(ctx context.Context, run model.SyncRun) error {
	return s.ch.InsertSyncRun(ctx, run)
}

// checkFeedPrefix rejects a range broader than the per-family floor.
func checkFeedPrefix(cidr string) error {
	p, err := netip.ParsePrefix(cidr)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrBadInput, err)
	}
	floor := minFeedPrefixV6
	if p.Addr().Is4() {
		floor = minFeedPrefixV4
	}
	if p.Bits() < floor {
		return fmt.Errorf("%w: range %s is broader than the /%d floor", ErrImplausibleSnapshot, cidr, floor)
	}
	return nil
}

// reasonLess orders two reasons for the same range deterministically by their
// sblid, so a duplicate feed entry always resolves to the same stored reason.
func reasonLess(a, b map[string]any) bool {
	as, _ := a["sblid"].(string)
	bs, _ := b["sblid"].(string)
	return as < bs
}

// RangeRefreshAfter is the re-assert window: an active range whose latest row
// is older than this gets a fresh row on the next sync even when nothing
// changed. This is what makes the DDL's 1-year TTL safe — without it, a range
// sitting unchanged in the feed for over a year would silently unblock when
// TTL dropped its latest row. Keep well below the TTL.
const RangeRefreshAfter = 90 * 24 * time.Hour

// Plausibility guards on a feed snapshot. A feed is upstream data we do not
// control, so two catastrophic shapes are refused outright rather than
// enforced at the edge:
//
//   - prefixes broader than the floors below (a single "0.0.0.0/0" line would
//     block the entire internet). Spamhaus DROP's own broadest entries are
//     /12 (v4) and /29 (v6), so these floors leave plenty of headroom.
//   - a snapshot that would delist a large share of the stored ranges at once
//     (mass unblock — e.g. an attacker delisting their own networks).
//
// Both are hard failures: the previous snapshot stays enforced and the sync
// endpoint reports the error, which surfaces as a failed CronJob.
const (
	minFeedPrefixV4 = 8
	minFeedPrefixV6 = 19

	// maxDelistRatio applies only above minRangesForRatioGuard, so the first
	// import and small test datasets are unaffected.
	maxDelistRatio         = 0.3
	minRangesForRatioGuard = 100
)

// planRangeSync computes the blocked_ranges rows a snapshot requires: rows to
// append (new / refreshed / delisted ranges) plus the Redis membership diff.
// desired maps canonical CIDR to its reason; active holds the source's
// currently active entries.
func planRangeSync(now time.Time, source model.Source, desired map[string]map[string]any, active []model.RangeEntry) (rows []model.RangeEntry, add, rem []string) {
	current := make(map[string]model.RangeEntry, len(active))
	for _, e := range active {
		current[e.CIDR] = e
	}
	for cidr, reason := range desired {
		cur, ok := current[cidr]
		if !ok {
			rows = append(rows, model.RangeEntry{
				CIDR: cidr, Source: source, Reason: reason, CreatedAt: now,
			})
			add = append(add, cidr)
			continue
		}
		// Membership is unchanged; a new row records the new reason, or —
		// for rows nearing the table TTL — re-asserts the range (see
		// RangeRefreshAfter).
		if !reasonsEqual(cur.Reason, reason) || now.Sub(cur.CreatedAt) > RangeRefreshAfter {
			rows = append(rows, model.RangeEntry{
				CIDR: cidr, Source: source, Reason: reason, CreatedAt: now,
			})
		}
	}
	for _, e := range active {
		if _, ok := desired[e.CIDR]; !ok {
			rows = append(rows, model.RangeEntry{
				CIDR: e.CIDR, Source: source, Reason: e.Reason, CreatedAt: now, Deleted: true,
			})
			rem = append(rem, e.CIDR)
		}
	}
	return rows, add, rem
}

// reasonsEqual compares reason maps via their canonical JSON encoding
// (encoding/json sorts map keys, so the comparison is deterministic). nil and
// empty are equal — marshalReason stores both as "{}".
func reasonsEqual(a, b map[string]any) bool {
	if len(a) != len(b) {
		return false
	}
	if len(a) == 0 {
		return true
	}
	ja, errA := json.Marshal(a)
	jb, errB := json.Marshal(b)
	if errA != nil || errB != nil {
		return false
	}
	return string(ja) == string(jb)
}

// ListRanges returns current-state rows (each range's latest), filtered and
// paginated in memory like ListBlocks.
func (s *Service) ListRanges(ctx context.Context, f RangeListFilter) ([]model.RangeEntry, int, error) {
	all, err := s.ch.LatestRanges(ctx)
	if err != nil {
		return nil, 0, err
	}
	filtered := all[:0]
	for _, e := range all {
		if f.Source != "" && e.Source != model.Source(f.Source) {
			continue
		}
		if f.ActiveOnly && !e.Active {
			continue
		}
		if f.Query != "" && !strings.Contains(e.CIDR, f.Query) {
			continue
		}
		filtered = append(filtered, e)
	}
	total := len(filtered)
	return paginate(filtered, f.Offset, f.Limit), total, nil
}

// RangeListFilter carries GET /v1/ranges query parameters.
type RangeListFilter struct {
	Source     string
	ActiveOnly bool
	Query      string
	Limit      int
	Offset     int
}

// RangeHistory returns all rows for a range, oldest first.
func (s *Service) RangeHistory(ctx context.Context, value string) ([]model.RangeEntry, error) {
	cidr, err := model.NormalizeCIDR(value)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadInput, err)
	}
	return s.ch.RangeHistory(ctx, cidr)
}

// validateManualRange normalizes a dashboard-supplied CIDR and applies the
// same breadth floor as the feed guards — a fat-fingered "1.0.0.0/2" would
// block a large part of the internet just as effectively as a broken feed.
// Errors wrap ErrBadInput (HTTP 400): unlike a feed snapshot, this is direct
// operator input, not an implausible upstream.
func validateManualRange(value string) (string, error) {
	cidr, err := model.NormalizeCIDR(value)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrBadInput, err)
	}
	p, _ := netip.ParsePrefix(cidr) // NormalizeCIDR only returns parseable prefixes
	floor := minFeedPrefixV6
	if p.Addr().Is4() {
		floor = minFeedPrefixV4
	}
	if p.Bits() < floor {
		return "", fmt.Errorf("%w: range %s is broader than the /%d floor", ErrBadInput, cidr, floor)
	}
	return cidr, nil
}

// BlockRange appends a manual blocked_ranges row (source=dashboard) and
// projects it to Redis. Manual ranges share the table with feed ranges but
// never interact with them: the feed sync diffs only its own source, and the
// kill switch leaves manual sources enforced (same rule as manual blocks).
// The reconciler re-asserts manual rows older than RangeRefreshAfter so the
// table's 1-year TTL cannot silently unblock a long-lived manual range.
func (s *Service) BlockRange(ctx context.Context, in model.RangeUpsert, actor string) (model.RangeEntry, error) {
	cidr, err := validateManualRange(in.CIDR)
	if err != nil {
		return model.RangeEntry{}, err
	}
	entry := model.RangeEntry{
		CIDR:      cidr,
		Source:    model.SourceDashboard,
		Reason:    in.Reason,
		CreatedAt: time.Now(),
		Active:    true,
	}
	if err := s.ch.InsertRanges(ctx, []model.RangeEntry{entry}); err != nil {
		return model.RangeEntry{}, err
	}
	s.log.Info("range blocked", "cidr", cidr, "actor", actor)

	if _, err := s.rd.ApplyDiff(ctx, map[string]redisstore.SetDiff{
		redisstore.KeyBlockedRanges: {Add: []string{cidr}},
	}); err != nil {
		s.log.Warn("redis ranges fast-path failed; reconciler will fix", "cidr", cidr, "err", err)
	}
	return entry, nil
}

// UnblockRange delists a manually blocked range (a new deleted=true row).
// Feed-managed ranges are refused: the next sync would just re-list them —
// exempting a customer IP from a feed range is what the whitelist is for.
func (s *Service) UnblockRange(ctx context.Context, value, actor string) error {
	cidr, err := model.NormalizeCIDR(value)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrBadInput, err)
	}
	hist, err := s.ch.RangeHistory(ctx, cidr)
	if err != nil {
		return err
	}
	if len(hist) == 0 {
		return ErrNotFound
	}
	cur := hist[len(hist)-1]
	if cur.Deleted {
		return ErrNotFound
	}
	if cur.Source != model.SourceDashboard {
		return fmt.Errorf("%w: range %s is managed by feed %q — it would be re-listed on the next sync; whitelist an IP to exempt it",
			ErrBadInput, cidr, cur.Source)
	}
	row := model.RangeEntry{
		CIDR:      cidr,
		Source:    cur.Source,
		Reason:    cur.Reason,
		CreatedAt: time.Now(),
		Deleted:   true,
	}
	if err := s.ch.InsertRanges(ctx, []model.RangeEntry{row}); err != nil {
		return err
	}
	s.log.Info("range unblocked", "cidr", cidr, "actor", actor)

	if _, err := s.rd.ApplyDiff(ctx, map[string]redisstore.SetDiff{
		redisstore.KeyBlockedRanges: {Rem: []string{cidr}},
	}); err != nil {
		s.log.Warn("redis ranges fast-path remove failed; reconciler will fix", "cidr", cidr, "err", err)
	}
	return nil
}

// AddWhitelist appends a whitelist entry and projects it to Redis.
func (s *Service) AddWhitelist(ctx context.Context, in model.WhitelistUpsert, actor string) (model.WhitelistEntry, error) {
	ip, err := normalizeIP(in.Value)
	if err != nil {
		return model.WhitelistEntry{}, err
	}
	e := model.WhitelistEntry{Value: ip, Reason: in.Reason, CreatedAt: time.Now()}
	if err := s.ch.InsertWhitelist(ctx, e); err != nil {
		return model.WhitelistEntry{}, err
	}
	s.log.Info("whitelist added", "value", ip, "actor", actor)
	if _, err := s.rd.ApplyDiff(ctx, map[string]redisstore.SetDiff{
		redisstore.KeyWhitelistIPs: {Add: []string{ip}},
	}); err != nil {
		s.log.Warn("redis whitelist fast-path failed; reconciler will fix", "value", ip, "err", err)
	}
	return e, nil
}

// ListWhitelist returns the IPs whose latest whitelist row is not deleted.
func (s *Service) ListWhitelist(ctx context.Context) ([]model.WhitelistEntry, error) {
	return s.ch.ActiveWhitelist(ctx)
}

// DeleteWhitelist records a whitelist removal (new row with deleted = true).
func (s *Service) DeleteWhitelist(ctx context.Context, value, actor string) error {
	ip, err := normalizeIP(value)
	if err != nil {
		return err
	}
	e := model.WhitelistEntry{Value: ip, CreatedAt: time.Now(), Deleted: true}
	if err := s.ch.InsertWhitelist(ctx, e); err != nil {
		return err
	}
	s.log.Info("whitelist removed", "value", ip, "actor", actor)
	if _, err := s.rd.ApplyDiff(ctx, map[string]redisstore.SetDiff{
		redisstore.KeyWhitelistIPs: {Rem: []string{ip}},
	}); err != nil {
		s.log.Warn("redis whitelist fast-path remove failed; reconciler will fix", "value", ip, "err", err)
	}
	return nil
}

// KillSwitch returns the current kill-switch state.
func (s *Service) KillSwitch(ctx context.Context) (model.KillSwitch, error) {
	return s.ch.GetKillSwitch(ctx)
}

// SetKillSwitch flips the automatic-blocking kill switch. The caller is
// expected to trigger a reconcile afterwards so the edge read model converges
// immediately. actor is logged only — the table has no actor column; the
// append-only rows are the history.
func (s *Service) SetKillSwitch(ctx context.Context, enabled bool, actor string) (model.KillSwitch, error) {
	ks := model.KillSwitch{Enabled: enabled, ChangedAt: time.Now()}
	if err := s.ch.SetKillSwitch(ctx, ks); err != nil {
		return model.KillSwitch{}, err
	}
	s.log.Info("kill switch flipped", "enabled", enabled, "actor", actor)
	return ks, nil
}

// Version returns the current Redis read-model version.
func (s *Service) Version(ctx context.Context) (int64, error) {
	return s.rd.Version(ctx)
}

func paginate[T any](items []T, offset, limit int) []T {
	if offset < 0 {
		offset = 0
	}
	if offset >= len(items) {
		return []T{}
	}
	end := len(items)
	if limit > 0 && offset+limit < end {
		end = offset + limit
	}
	return items[offset:end]
}
