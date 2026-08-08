// Package api exposes the REST surface described in api/openapi.yaml.
package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/acme/netbouncer/api/internal/feed"
	"github.com/acme/netbouncer/api/internal/service"
)

// Reconciler is the subset the API needs to trigger a manual sync.
type Reconciler interface {
	ReconcileOnce(ctx context.Context) error
}

// Readiness reports whether backing stores are reachable.
type Readiness interface {
	Ping(ctx context.Context) error
}

// FeedManager is the subset of the feed syncer the API needs: last-sync state
// and running a synchronous sync (driven by the k8s CronJob).
type FeedManager interface {
	Statuses() []feed.Status
	Sync(ctx context.Context, name string) (service.RangeSyncResult, error)
}

// Server holds handler dependencies.
type Server struct {
	svc        *service.Service
	rec        Reconciler
	log        *slog.Logger
	authTokens map[string]string // token -> service label
	redis      Readiness
	click      Readiness
	feeds      FeedManager
}

// NewServer builds a Server.
func NewServer(svc *service.Service, rec Reconciler, log *slog.Logger, authTokens map[string]string, redis, click Readiness, feeds FeedManager) *Server {
	return &Server{svc: svc, rec: rec, log: log, authTokens: authTokens, redis: redis, click: click, feeds: feeds}
}

// --- JSON helpers ---

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if v != nil {
		_ = json.NewEncoder(w).Encode(v)
	}
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}
