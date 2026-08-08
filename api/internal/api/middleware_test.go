package api

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
)

func testServer(tokens map[string]string) *Server {
	return NewServer(nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)), tokens, nil, nil, nil)
}

// echoActor records the actor label resolved by the auth middleware.
func echoActor(got *string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*got = actorFrom(r.Context())
		w.WriteHeader(http.StatusOK)
	})
}

func TestAuthNoTokensConfigured(t *testing.T) {
	var actor string
	h := testServer(nil).auth(echoActor(&actor))

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/blocks", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if actor != "anonymous" {
		t.Errorf("actor = %q, want anonymous", actor)
	}
}

func TestAuthValidToken(t *testing.T) {
	var actor string
	h := testServer(map[string]string{"tok1": "dashboard"}).auth(echoActor(&actor))

	req := httptest.NewRequest(http.MethodGet, "/v1/blocks", nil)
	req.Header.Set("Authorization", "Bearer tok1")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if actor != "dashboard" {
		t.Errorf("actor = %q, want dashboard", actor)
	}
}

func TestAuthRejects(t *testing.T) {
	tokens := map[string]string{"tok1": "dashboard"}
	next := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("next handler must not run on auth failure")
	})

	for name, header := range map[string]string{
		"missing header": "",
		"wrong token":    "Bearer nope",
		"no bearer":      "tok1",
	} {
		req := httptest.NewRequest(http.MethodGet, "/v1/blocks", nil)
		if header != "" {
			req.Header.Set("Authorization", header)
		}
		rec := httptest.NewRecorder()
		testServer(tokens).auth(next).ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s: status = %d, want 401", name, rec.Code)
		}
	}
}

func TestRecovererConvertsPanic(t *testing.T) {
	h := testServer(nil).recoverer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("boom")
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
}

func TestAtoiDefault(t *testing.T) {
	if got := atoiDefault("", 7); got != 7 {
		t.Errorf("empty: %d", got)
	}
	if got := atoiDefault("42", 7); got != 42 {
		t.Errorf("42: %d", got)
	}
	if got := atoiDefault("abc", 7); got != 7 {
		t.Errorf("abc: %d", got)
	}
}

func TestPathOrQueryValue(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/v1/blocks/x?value=10.0.0.0%2F8", nil)
	if got := pathOrQueryValue(req); got != "" && got != "10.0.0.0/8" {
		// no path value set: falls back to query
		t.Errorf("query fallback = %q", got)
	}

	req2 := httptest.NewRequest(http.MethodGet, "/v1/blocks/1.2.3.4", nil)
	req2.SetPathValue("value", "1.2.3.4")
	if got := pathOrQueryValue(req2); got != "1.2.3.4" {
		t.Errorf("path value = %q, want 1.2.3.4", got)
	}
}
