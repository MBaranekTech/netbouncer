package feed

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/acme/netbouncer/api/internal/metrics"
	"github.com/acme/netbouncer/api/internal/model"
	"github.com/acme/netbouncer/api/internal/service"
)

// syncTimeout bounds one download + diff + insert cycle.
const syncTimeout = 5 * time.Minute

// Throttling backstop. The CronJob schedule owns the cadence (Spamhaus allows
// at most one fetch per hour); these windows only stop a runaway loop or a
// leaked token from hammering Spamhaus into banning our egress IP.
//
// The two windows differ on purpose: re-downloading a feed we just applied is
// pointless, but retrying a FAILED sync is legitimate — the k8s Job retries on
// backoff, and an operator retries after fixing the cause — so a failure must
// not lock the endpoint for minutes.
const (
	minSuccessInterval = 5 * time.Minute
	minRetryInterval   = 30 * time.Second
)

// ErrUnknownFeed is returned for a feed name the syncer does not manage.
var ErrUnknownFeed = errors.New("unknown feed")

// ErrTooSoon rejects a sync issued within minFetchInterval of the last one.
var ErrTooSoon = errors.New("feed synced too recently")

// Status is the last-sync state reported by GET /v1/feeds. It lives in memory
// only (a restart clears it); the Prometheus gauges are the durable signal to
// alert on.
type Status struct {
	Feed          string     `json:"feed"`
	LastSyncAt    *time.Time `json:"last_sync_at,omitempty"`
	LastSuccessAt *time.Time `json:"last_success_at,omitempty"`
	LastError     string     `json:"last_error,omitempty"`
	Records       int        `json:"records"` // ranges in the last successful snapshot
	Added         int        `json:"added"`   // last successful sync
	Removed       int        `json:"removed"` // last successful sync
	Skipped       bool       `json:"skipped"` // last sync skipped (kill switch engaged)
	Copyright     string     `json:"copyright,omitempty"`
}

// Syncer pulls the Spamhaus DROP feed and applies the snapshot through the
// service layer. There is no scheduling here — an external scheduler (e.g. a
// Kubernetes CronJob or cron + curl) drives it via
// POST /v1/feeds/spamhaus_drop/sync, so cadence lives with the scheduler and
// a failed sync is a failed job. Spamhaus asks for at most one fetch per
// hour — that is the schedule's contract to keep.
type Syncer struct {
	client *Client
	svc    *service.Service
	log    *slog.Logger

	// syncing serializes whole sync cycles. Two overlapping syncs would each
	// diff against a pre-insert snapshot and could interleave their inserts,
	// leaving a delist row and a re-list row racing for "latest" on the same
	// range (and double-fetching from Spamhaus).
	syncing sync.Mutex

	mu     sync.Mutex // guards status only
	status Status
}

// NewSyncer builds a Syncer.
func NewSyncer(client *Client, svc *service.Service, log *slog.Logger) *Syncer {
	return &Syncer{
		client: client,
		svc:    svc,
		log:    log,
		status: Status{Feed: SpamhausDrop},
	}
}

// Sync synchronously downloads the named feed and applies the snapshot,
// returning what changed. A failed download or a kill-switch skip leaves the
// stored ranges untouched — the previous snapshot stays enforced.
func (s *Syncer) Sync(ctx context.Context, name string) (service.RangeSyncResult, error) {
	if name != SpamhausDrop {
		return service.RangeSyncResult{}, ErrUnknownFeed
	}
	if !s.syncing.TryLock() {
		return service.RangeSyncResult{}, fmt.Errorf("%w: a sync is already running", ErrTooSoon)
	}
	defer s.syncing.Unlock()

	s.mu.Lock()
	lastAttempt, lastSuccess := s.status.LastSyncAt, s.status.LastSuccessAt
	s.mu.Unlock()
	if err := throttle(lastAttempt, lastSuccess, time.Now()); err != nil {
		return service.RangeSyncResult{}, err
	}

	ctx, cancel := context.WithTimeout(ctx, syncTimeout)
	defer cancel()

	now := time.Now()
	items, copyright, err := s.client.Fetch(ctx)
	if err != nil {
		s.recordFailure(now, err)
		s.recordRun(ctx, now, 0, service.RangeSyncResult{}, err)
		return service.RangeSyncResult{}, err
	}
	res, err := s.svc.SyncRanges(ctx, model.SourceSpamhausDrop, items, "feed")
	if err != nil {
		s.recordFailure(now, err)
		s.recordRun(ctx, now, len(items), res, err)
		return res, err
	}
	s.recordRun(ctx, now, len(items), res, nil)

	s.mu.Lock()
	s.status.LastSyncAt = &now
	s.status.LastError = ""
	s.status.Skipped = res.Skipped
	if !res.Skipped {
		s.status.LastSuccessAt = &now
		s.status.Records = len(items) - res.Invalid
		s.status.Added = res.Added
		s.status.Removed = res.Removed
		s.status.Copyright = copyright
	}
	s.mu.Unlock()

	if res.Skipped {
		s.log.Info("feed sync skipped: kill switch engaged", "feed", SpamhausDrop)
		return res, nil
	}
	metrics.FeedLastSuccess.WithLabelValues(SpamhausDrop).Set(float64(now.Unix()))
	metrics.FeedRecords.WithLabelValues(SpamhausDrop).Set(float64(len(items) - res.Invalid))
	s.log.Info("feed synced", "feed", SpamhausDrop,
		"records", len(items), "added", res.Added, "removed", res.Removed,
		"refreshed", res.Refreshed, "invalid", res.Invalid)
	return res, nil
}

// throttle enforces the two windows above: a recent success blocks a pointless
// re-download, a very recent attempt blocks a tight loop.
func throttle(lastAttempt, lastSuccess *time.Time, now time.Time) error {
	if lastSuccess != nil && now.Sub(*lastSuccess) < minSuccessInterval {
		return fmt.Errorf("%w: synced successfully %s ago, minimum interval is %s",
			ErrTooSoon, now.Sub(*lastSuccess).Truncate(time.Second), minSuccessInterval)
	}
	if lastAttempt != nil && now.Sub(*lastAttempt) < minRetryInterval {
		return fmt.Errorf("%w: last attempt %s ago, retry allowed after %s",
			ErrTooSoon, now.Sub(*lastAttempt).Truncate(time.Second), minRetryInterval)
	}
	return nil
}

// recordRunTimeout bounds the sync_runs insert — detached from the sync
// context so the row can still be written when the sync itself timed out.
const recordRunTimeout = 10 * time.Second

// recordRun appends the sync_runs row for this attempt, best effort: every
// attempt is recorded — including a zero-diff run, which writes nothing to
// blocked_ranges and would otherwise be invisible in ClickHouse. A failure is
// only logged; the run record must not fail a sync that already succeeded,
// and a missing table just means the image runs ahead of the schema
// migration.
func (s *Syncer) recordRun(ctx context.Context, started time.Time, records int, res service.RangeSyncResult, syncErr error) {
	run := model.SyncRun{
		Feed:      SpamhausDrop,
		Status:    model.SyncRunOK,
		Records:   records,
		Added:     res.Added,
		Removed:   res.Removed,
		Refreshed: res.Refreshed,
		Invalid:   res.Invalid,
		Duration:  time.Since(started),
		CreatedAt: started,
	}
	switch {
	case syncErr != nil:
		run.Status = model.SyncRunError
		run.Error = syncErr.Error()
	case res.Skipped:
		run.Status = model.SyncRunSkipped
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordRunTimeout)
	defer cancel()
	if err := s.svc.RecordSyncRun(ctx, run); err != nil {
		s.log.Warn("sync run not recorded", "feed", SpamhausDrop, "err", err)
	}
}

func (s *Syncer) recordFailure(at time.Time, err error) {
	s.mu.Lock()
	s.status.LastSyncAt = &at
	s.status.LastError = err.Error()
	s.status.Skipped = false
	s.mu.Unlock()
}

// Statuses reports the state of all feeds (currently just Spamhaus DROP).
func (s *Syncer) Statuses() []Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return []Status{s.status}
}
