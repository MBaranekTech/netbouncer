package api

import (
	"net/http"

	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Handler builds the full HTTP handler (routes + middleware chain).
// Uses the Go 1.22+ ServeMux method/path patterns.
func (s *Server) Handler() http.Handler {
	root := http.NewServeMux()

	// Unauthenticated health/observability.
	root.HandleFunc("GET /healthz", s.handleHealthz)
	root.HandleFunc("GET /readyz", s.handleReadyz)
	root.Handle("GET /metrics", promhttp.Handler())

	// Authenticated v1 API.
	v1 := http.NewServeMux()
	v1.HandleFunc("GET /v1/blocks", s.handleListBlocks)
	v1.HandleFunc("POST /v1/blocks", s.handleUpsertBlock)
	v1.HandleFunc("POST /v1/blocks/bulk", s.handleBulkUpsert)
	v1.HandleFunc("GET /v1/blocks/{value}", s.handleGetBlock)
	v1.HandleFunc("DELETE /v1/blocks/{value}", s.handleDeleteBlock)
	v1.HandleFunc("GET /v1/blocks/{value}/history", s.handleBlockHistory)
	v1.HandleFunc("GET /v1/ip/{ip}/status", s.handleIPStatus)
	v1.HandleFunc("GET /v1/ranges", s.handleListRanges)
	v1.HandleFunc("POST /v1/ranges", s.handleBlockRange)
	v1.HandleFunc("GET /v1/ranges/{value}/history", s.handleRangeHistory)
	v1.HandleFunc("DELETE /v1/ranges/{value}", s.handleDeleteRange)
	v1.HandleFunc("GET /v1/feeds", s.handleListFeeds)
	v1.HandleFunc("POST /v1/feeds/{feed}/sync", s.handleFeedSync)
	v1.HandleFunc("GET /v1/whitelist", s.handleListWhitelist)
	v1.HandleFunc("POST /v1/whitelist", s.handleAddWhitelist)
	v1.HandleFunc("DELETE /v1/whitelist/{value}", s.handleDeleteWhitelist)
	v1.HandleFunc("GET /v1/killswitch", s.handleGetKillSwitch)
	v1.HandleFunc("PUT /v1/killswitch", s.handleSetKillSwitch)
	v1.HandleFunc("POST /v1/reconcile", s.handleReconcile)
	v1.HandleFunc("GET /v1/version", s.handleVersion)

	root.Handle("/v1/", s.auth(v1))

	return s.recoverer(s.logging(root))
}
