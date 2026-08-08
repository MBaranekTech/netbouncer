package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/acme/netbouncer/api/internal/feed"
	"github.com/acme/netbouncer/api/internal/model"
	"github.com/acme/netbouncer/api/internal/service"
)

// pathOrQueryValue reads {value} from the path, falling back to ?value=.
func pathOrQueryValue(r *http.Request) string {
	if v := r.PathValue("value"); v != "" {
		return v
	}
	return r.URL.Query().Get("value")
}

// writeSvcErr maps service errors to HTTP statuses.
func writeSvcErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, service.ErrNotFound):
		writeErr(w, http.StatusNotFound, "not found")
	case errors.Is(err, service.ErrBadInput):
		writeErr(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, service.ErrKillSwitchEngaged):
		writeErr(w, http.StatusLocked, err.Error())
	default:
		writeErr(w, http.StatusInternalServerError, err.Error())
	}
}

func (s *Server) handleListBlocks(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := service.ListFilter{
		Source:     q.Get("source"),
		Action:     q.Get("action"),
		ActiveOnly: q.Get("active") == "true",
		Query:      q.Get("q"),
		Limit:      atoiDefault(q.Get("limit"), 100),
		Offset:     atoiDefault(q.Get("offset"), 0),
	}
	items, total, err := s.svc.ListBlocks(r.Context(), f)
	if err != nil {
		writeSvcErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": total})
}

func (s *Server) handleUpsertBlock(w http.ResponseWriter, r *http.Request) {
	var in model.BlockUpsert
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	entry, err := s.svc.UpsertBlock(r.Context(), in, actorFrom(r.Context()))
	if err != nil {
		writeSvcErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, entry)
}

func (s *Server) handleBulkUpsert(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Items []model.BlockUpsert `json:"items"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	res := s.svc.BulkUpsertBlocks(r.Context(), body.Items, actorFrom(r.Context()))
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleGetBlock(w http.ResponseWriter, r *http.Request) {
	entry, err := s.svc.GetBlock(r.Context(), pathOrQueryValue(r))
	if err != nil {
		writeSvcErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, entry)
}

func (s *Server) handleDeleteBlock(w http.ResponseWriter, r *http.Request) {
	err := s.svc.DeleteBlock(r.Context(), pathOrQueryValue(r), r.URL.Query().Get("reason"), actorFrom(r.Context()))
	if err != nil {
		writeSvcErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleBlockHistory(w http.ResponseWriter, r *http.Request) {
	hist, err := s.svc.BlockHistory(r.Context(), pathOrQueryValue(r))
	if err != nil {
		writeSvcErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, hist)
}

func (s *Server) handleIPStatus(w http.ResponseWriter, r *http.Request) {
	status, err := s.svc.IPStatus(r.Context(), r.PathValue("ip"))
	if err != nil {
		writeSvcErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (s *Server) handleListRanges(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := service.RangeListFilter{
		Source:     q.Get("source"),
		ActiveOnly: q.Get("active") == "true",
		Query:      q.Get("q"),
		Limit:      clampLimit(atoiDefault(q.Get("limit"), 100), 5000),
		Offset:     atoiDefault(q.Get("offset"), 0),
	}
	items, total, err := s.svc.ListRanges(r.Context(), f)
	if err != nil {
		writeSvcErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": total})
}

func (s *Server) handleBlockRange(w http.ResponseWriter, r *http.Request) {
	var in model.RangeUpsert
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	entry, err := s.svc.BlockRange(r.Context(), in, actorFrom(r.Context()))
	if err != nil {
		writeSvcErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, entry)
}

func (s *Server) handleDeleteRange(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.UnblockRange(r.Context(), pathOrQueryValue(r), actorFrom(r.Context())); err != nil {
		writeSvcErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleRangeHistory(w http.ResponseWriter, r *http.Request) {
	hist, err := s.svc.RangeHistory(r.Context(), pathOrQueryValue(r))
	if err != nil {
		writeSvcErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, hist)
}

func (s *Server) handleListFeeds(w http.ResponseWriter, _ *http.Request) {
	if s.feeds == nil {
		writeJSON(w, http.StatusOK, []any{})
		return
	}
	writeJSON(w, http.StatusOK, s.feeds.Statuses())
}

// handleFeedSync runs a feed sync synchronously so the driving CronJob's exit
// status reflects the outcome: 200 + result on success (including a
// kill-switch skip, which is intentional), non-2xx on failure.
func (s *Server) handleFeedSync(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("feed")
	if s.feeds == nil {
		writeErr(w, http.StatusNotFound, "unknown feed")
		return
	}
	res, err := s.feeds.Sync(r.Context(), name)
	switch {
	case errors.Is(err, feed.ErrUnknownFeed):
		writeErr(w, http.StatusNotFound, "unknown feed")
		return
	case errors.Is(err, feed.ErrTooSoon):
		writeErr(w, http.StatusTooManyRequests, err.Error())
		return
	case errors.Is(err, feed.ErrFeedFetch), errors.Is(err, service.ErrImplausibleSnapshot):
		// Upstream's fault (unreachable, truncated, or refused as implausible);
		// the previous snapshot stays enforced either way.
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	case err != nil:
		// Ours (ClickHouse, Redis, kill-switch lookup).
		writeSvcErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"feed":      name,
		"added":     res.Added,
		"removed":   res.Removed,
		"refreshed": res.Refreshed,
		"invalid":   res.Invalid,
		"skipped":   res.Skipped,
	})
}

func (s *Server) handleListWhitelist(w http.ResponseWriter, r *http.Request) {
	items, err := s.svc.ListWhitelist(r.Context())
	if err != nil {
		writeSvcErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleAddWhitelist(w http.ResponseWriter, r *http.Request) {
	var in model.WhitelistUpsert
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	entry, err := s.svc.AddWhitelist(r.Context(), in, actorFrom(r.Context()))
	if err != nil {
		writeSvcErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, entry)
}

func (s *Server) handleDeleteWhitelist(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.DeleteWhitelist(r.Context(), pathOrQueryValue(r), actorFrom(r.Context())); err != nil {
		writeSvcErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleGetKillSwitch(w http.ResponseWriter, r *http.Request) {
	ks, err := s.svc.KillSwitch(r.Context())
	if err != nil {
		writeSvcErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ks)
}

func (s *Server) handleSetKillSwitch(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Enabled *bool `json:"enabled"`
		// Reason is accepted for operator context but only logged — the
		// killswitch table has no reason column; its rows are the history.
		Reason string `json:"reason"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if in.Enabled == nil {
		writeErr(w, http.StatusBadRequest, "enabled is required")
		return
	}
	ks, err := s.svc.SetKillSwitch(r.Context(), *in.Enabled, actorFrom(r.Context()))
	if err != nil {
		writeSvcErr(w, err)
		return
	}
	if in.Reason != "" {
		s.log.Info("kill switch reason", "enabled", *in.Enabled, "reason", in.Reason)
	}
	// Converge the edge read model immediately (same pattern as /v1/reconcile);
	// the periodic reconciler is the backstop if this one fails.
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err := s.rec.ReconcileOnce(ctx); err != nil {
			s.log.Error("kill-switch reconcile failed", "err", err)
		}
	}()
	writeJSON(w, http.StatusOK, ks)
}

func (s *Server) handleReconcile(w http.ResponseWriter, _ *http.Request) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err := s.rec.ReconcileOnce(ctx); err != nil {
			s.log.Error("manual reconcile failed", "err", err)
		}
	}()
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "reconcile scheduled"})
}

func (s *Server) handleVersion(w http.ResponseWriter, r *http.Request) {
	v, err := s.svc.Version(r.Context())
	if err != nil {
		writeSvcErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"version": v})
}

func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleReadyz(w http.ResponseWriter, r *http.Request) {
	if err := s.redis.Ping(r.Context()); err != nil {
		writeErr(w, http.StatusServiceUnavailable, "redis: "+err.Error())
		return
	}
	if err := s.click.Ping(r.Context()); err != nil {
		writeErr(w, http.StatusServiceUnavailable, "clickhouse: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

func atoiDefault(s string, def int) int {
	if s == "" {
		return def
	}
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	return def
}

// clampLimit keeps a client-supplied page size within the documented bounds
// (a negative limit would otherwise mean "everything").
func clampLimit(n, max int) int {
	if n <= 0 {
		return max
	}
	if n > max {
		return max
	}
	return n
}
