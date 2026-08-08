// Package reconciler converges the Redis read model to the ClickHouse source
// of truth using set operations, and refreshes the Prometheus gauges.
//
// There is no hit-counter drain: how often an IP was actually blocked is
// evaluated from access_log in ClickHouse by the scoring side, not counted by
// the edge or this service.
package reconciler

import (
	"context"
	"log/slog"
	"time"

	"github.com/acme/netbouncer/api/internal/metrics"
	"github.com/acme/netbouncer/api/internal/model"
	"github.com/acme/netbouncer/api/internal/service"
	"github.com/acme/netbouncer/api/internal/store/chstore"
	"github.com/acme/netbouncer/api/internal/store/redisstore"
)

// Reconciler runs the periodic sync loop.
type Reconciler struct {
	ch            *chstore.Store
	rd            *redisstore.Store
	log           *slog.Logger
	reconcileEver time.Duration
}

// New builds a Reconciler.
func New(ch *chstore.Store, rd *redisstore.Store, log *slog.Logger, reconcile time.Duration) *Reconciler {
	return &Reconciler{ch: ch, rd: rd, log: log, reconcileEver: reconcile}
}

// Run starts the background loop and blocks until ctx is cancelled.
func (r *Reconciler) Run(ctx context.Context) {
	ticker := time.NewTicker(r.reconcileEver)
	defer ticker.Stop()

	// Prime the read model once at startup.
	if err := r.ReconcileOnce(ctx); err != nil {
		r.log.Error("initial reconcile failed", "err", err)
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := r.ReconcileOnce(ctx); err != nil {
				r.log.Error("reconcile failed", "err", err)
			}
		}
	}
}

// ReconcileOnce makes Redis match the active state in ClickHouse via set diffs
// and refreshes the Prometheus gauges.
func (r *Reconciler) ReconcileOnce(ctx context.Context) error {
	blocks, err := r.ch.ActiveBlocks(ctx)
	if err != nil {
		return err
	}
	// A missing blocked_ranges table (image deployed ahead of the out-of-band
	// applied DDL) must not stall the whole reconcile — blocks and whitelist
	// have to keep converging, or a Redis eviction would never be rebuilt.
	ranges, err := r.ch.ActiveRanges(ctx)
	if err != nil {
		if !chstore.IsUnknownTable(err) {
			return err
		}
		r.log.Error("blocked_ranges table missing; skipping range projection (apply the DDL)", "err", err)
		ranges = nil
	}
	whitelist, err := r.ch.ActiveWhitelist(ctx)
	if err != nil {
		return err
	}

	// TTL guard for manual ranges: blocked_ranges has a 1-year TTL and the
	// feed sync re-asserts only rows of its own source. Manual (dashboard)
	// ranges are re-asserted here instead — a fresh row well before the TTL,
	// or a range blocked manually over a year ago would silently unblock when
	// TTL dropped its latest row. Runs every cycle but fires at most once per
	// range per RangeRefreshAfter (the fresh row resets the clock).
	var reassert []model.RangeEntry
	now := time.Now()
	for _, e := range ranges {
		if e.Source == model.SourceDashboard && now.Sub(e.CreatedAt) > service.RangeRefreshAfter {
			e.CreatedAt = now
			reassert = append(reassert, e)
		}
	}
	if len(reassert) > 0 {
		if err := r.ch.InsertRanges(ctx, reassert); err != nil {
			r.log.Warn("manual range re-assert failed; retrying next cycle", "count", len(reassert), "err", err)
		} else {
			r.log.Info("re-asserted manual ranges against the TTL", "count", len(reassert))
		}
	}
	ks, err := r.ch.GetKillSwitch(ctx)
	if err != nil {
		return err
	}

	// Desired membership per Redis set.
	desired := map[string]map[string]struct{}{
		redisstore.KeyBlockedIPs:    {},
		redisstore.KeyBlockedRanges: {},
		redisstore.KeyWhitelistIPs:  {},
	}
	for _, b := range blocks {
		// Kill switch engaged: keep automatic (non-dashboard) blocks out of
		// the edge read model.
		if ks.Enabled && b.Source.Automatic() {
			continue
		}
		desired[redisstore.KeyBlockedIPs][b.Value] = struct{}{}
	}
	for _, e := range ranges {
		// Same kill-switch rule as blocks: automatic (feed) ranges are pulled,
		// manual (dashboard) ranges stay enforced.
		if ks.Enabled && e.Source.Automatic() {
			continue
		}
		// Re-validate before publishing: the edge builds a prefix matcher from
		// these members, and a row written outside the API (ops fix-up, other
		// tooling) must not be able to feed it garbage.
		cidr, err := model.NormalizeCIDR(e.CIDR)
		if err != nil || cidr != e.CIDR {
			r.log.Error("skipping non-canonical range from ClickHouse", "cidr", e.CIDR, "err", err)
			continue
		}
		desired[redisstore.KeyBlockedRanges][cidr] = struct{}{}
	}
	for _, w := range whitelist {
		desired[redisstore.KeyWhitelistIPs][w.Value] = struct{}{}
	}

	diffs := make(map[string]redisstore.SetDiff, len(desired))
	for key, want := range desired {
		current, err := r.rd.Members(ctx, key)
		if err != nil {
			return err
		}
		diffs[key] = diffSet(want, current)
	}

	changed, err := r.rd.ApplyDiff(ctx, diffs)
	if err != nil {
		return err
	}

	// Prometheus: overall blocklist size + kill-switch state, refreshed every
	// cycle regardless of whether Redis changed.
	metrics.BlockedIPs.Set(float64(len(desired[redisstore.KeyBlockedIPs])))
	metrics.BlockedRanges.Set(float64(len(desired[redisstore.KeyBlockedRanges])))
	metrics.SetKillSwitch(ks.Enabled)

	if changed {
		r.log.Info("reconciled read model",
			"blocked", len(desired[redisstore.KeyBlockedIPs]),
			"blocked_ranges", len(desired[redisstore.KeyBlockedRanges]),
			"whitelisted", len(whitelist),
			"killswitch", ks.Enabled)
	}
	return nil
}

// diffSet computes add (want\current) and rem (current\want).
func diffSet(want map[string]struct{}, current []string) redisstore.SetDiff {
	cur := make(map[string]struct{}, len(current))
	for _, v := range current {
		cur[v] = struct{}{}
	}
	var d redisstore.SetDiff
	for v := range want {
		if _, ok := cur[v]; !ok {
			d.Add = append(d.Add, v)
		}
	}
	for _, v := range current {
		if _, ok := want[v]; !ok {
			d.Rem = append(d.Rem, v)
		}
	}
	return d
}
