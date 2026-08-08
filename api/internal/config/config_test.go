package config

import (
	"testing"
	"time"
)

// clearEnv blanks every variable Load reads so host/CI environments cannot
// leak into the assertions (getenv treats "" as unset).
func clearEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"API_LISTEN", "BOUNCER_REDIS_HOST", "BOUNCER_REDIS_PORT", "BOUNCER_REDIS_DB", "BOUNCER_REDIS_PASSWORD",
		"CLICKHOUSE_DSN", "RECONCILE_INTERVAL", "API_AUTH_TOKENS",
	} {
		t.Setenv(k, "")
	}
}

func TestLoadDefaults(t *testing.T) {
	clearEnv(t)
	t.Setenv("CLICKHOUSE_DSN", "clickhouse://u:p@ch:9000/netbouncer_test")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.APIListen != ":8080" {
		t.Errorf("APIListen = %q", cfg.APIListen)
	}
	if cfg.Redis.Addr() != "redis:6379" {
		t.Errorf("Redis.Addr = %q", cfg.Redis.Addr())
	}
	if cfg.Redis.DB != 0 || cfg.Redis.Password != "" {
		t.Errorf("Redis defaults = %+v", cfg.Redis)
	}
	if cfg.ReconcileInterval != 15*time.Second {
		t.Errorf("ReconcileInterval = %v", cfg.ReconcileInterval)
	}
	if len(cfg.AuthTokens) != 0 {
		t.Errorf("AuthTokens = %v, want empty", cfg.AuthTokens)
	}
}

func TestLoadRequiresDSN(t *testing.T) {
	clearEnv(t)
	if _, err := Load(); err == nil {
		t.Fatal("Load without CLICKHOUSE_DSN should fail")
	}
}

func TestLoadOverridesAndFallbacks(t *testing.T) {
	clearEnv(t)
	t.Setenv("CLICKHOUSE_DSN", "clickhouse://ch:9000/db")
	t.Setenv("API_LISTEN", ":9999")
	t.Setenv("BOUNCER_REDIS_HOST", "other")
	t.Setenv("BOUNCER_REDIS_PORT", "6380")
	t.Setenv("RECONCILE_INTERVAL", "30s")
	// malformed values must fall back to defaults, not fail
	t.Setenv("BOUNCER_REDIS_DB", "not-a-number")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.APIListen != ":9999" {
		t.Errorf("APIListen = %q", cfg.APIListen)
	}
	if cfg.Redis.Addr() != "other:6380" {
		t.Errorf("Redis.Addr = %q", cfg.Redis.Addr())
	}
	if cfg.ReconcileInterval != 30*time.Second {
		t.Errorf("ReconcileInterval = %v", cfg.ReconcileInterval)
	}
	if cfg.Redis.DB != 0 {
		t.Errorf("malformed BOUNCER_REDIS_DB should fall back to 0, got %d", cfg.Redis.DB)
	}
}

func TestParseTokens(t *testing.T) {
	got := parseTokens(" dashboard:tok1 , scoring:tok2 ,malformed, empty:,")
	want := map[string]string{"tok1": "dashboard", "tok2": "scoring"}
	if len(got) != len(want) {
		t.Fatalf("parseTokens = %v, want %v", got, want)
	}
	for tok, label := range want {
		if got[tok] != label {
			t.Errorf("token %q -> %q, want %q", tok, got[tok], label)
		}
	}
	if len(parseTokens("")) != 0 {
		t.Error("empty input should produce no tokens")
	}
}
