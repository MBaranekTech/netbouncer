package api

import (
	"context"
	"net/http"
	"strings"
	"time"
)

type ctxKey string

const ctxActor ctxKey = "actor"

// actorFrom returns the calling service label stored by the auth middleware.
func actorFrom(ctx context.Context) string {
	if v, ok := ctx.Value(ctxActor).(string); ok {
		return v
	}
	return "unknown"
}

// auth validates the bearer token against the configured token->label map.
func (s *Server) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// If no tokens configured, allow all (dev convenience) but label as anonymous.
		if len(s.authTokens) == 0 {
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxActor, "anonymous")))
			return
		}
		// Require the Bearer scheme explicitly — TrimPrefix alone would let a
		// raw token (no scheme) through.
		const prefix = "Bearer "
		header := r.Header.Get("Authorization")
		if !strings.HasPrefix(header, prefix) {
			writeErr(w, http.StatusUnauthorized, "invalid or missing bearer token")
			return
		}
		label, ok := s.authTokens[strings.TrimSpace(strings.TrimPrefix(header, prefix))]
		if !ok {
			writeErr(w, http.StatusUnauthorized, "invalid or missing bearer token")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxActor, label)))
	})
}

// logging emits a structured line per request.
func (s *Server) logging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)
		s.log.Info("http",
			"method", r.Method,
			"path", r.URL.Path,
			"status", sw.status,
			"dur", time.Since(start).String(),
		)
	})
}

// recoverer converts panics into 500s.
func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.log.Error("panic", "err", rec, "path", r.URL.Path)
				writeErr(w, http.StatusInternalServerError, "internal error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}
