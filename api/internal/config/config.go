// Package config loads runtime configuration from environment variables.
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config is the full service configuration.
type Config struct {
	APIListen  string
	AuthTokens map[string]string // token -> service label

	Redis      RedisConfig
	ClickHouse ClickHouseConfig

	ReconcileInterval time.Duration
	Feed              FeedConfig
}

// FeedConfig configures the Spamhaus DROP feed source. There is no in-process
// scheduling — a k8s CronJob drives the sync via POST /v1/feeds/{feed}/sync
// (Spamhaus allows at most one fetch per hour; the schedule must respect it).
type FeedConfig struct {
	SpamhausV4URL string
	SpamhausV6URL string
}

// RedisConfig holds Redis connection settings.
type RedisConfig struct {
	Host     string
	Port     int
	DB       int
	Password string
}

// Addr returns host:port for the Redis client.
func (r RedisConfig) Addr() string { return fmt.Sprintf("%s:%d", r.Host, r.Port) }

// ClickHouseConfig holds the ClickHouse DSN (native protocol).
type ClickHouseConfig struct {
	// DSN's database selects the environment,
	// e.g. clickhouse://user:pass@host:9000/netbouncer_prod
	DSN string
}

// Load reads configuration from the environment, applying defaults.
func Load() (Config, error) {
	cfg := Config{
		APIListen: getenv("API_LISTEN", ":8080"),
		Redis: RedisConfig{
			Host:     getenv("BOUNCER_REDIS_HOST", "redis"),
			Port:     getenvInt("BOUNCER_REDIS_PORT", 6379),
			DB:       getenvInt("BOUNCER_REDIS_DB", 0),
			Password: getenv("BOUNCER_REDIS_PASSWORD", ""),
		},
		ClickHouse: ClickHouseConfig{
			DSN: getenv("CLICKHOUSE_DSN", ""),
		},
		ReconcileInterval: getenvDuration("RECONCILE_INTERVAL", 15*time.Second),
		AuthTokens:        parseTokens(getenv("API_AUTH_TOKENS", "")),
		Feed: FeedConfig{
			SpamhausV4URL: getenv("FEED_SPAMHAUS_V4_URL", "https://www.spamhaus.org/drop/drop_v4.json"),
			SpamhausV6URL: getenv("FEED_SPAMHAUS_V6_URL", "https://www.spamhaus.org/drop/drop_v6.json"),
		},
	}
	if cfg.ClickHouse.DSN == "" {
		return cfg, fmt.Errorf("CLICKHOUSE_DSN is required")
	}
	return cfg, nil
}

func getenv(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return def
}

func getenvInt(key string, def int) int {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

func getenvDuration(key string, def time.Duration) time.Duration {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return def
}

// parseTokens turns "dashboard:tok1,scoring:tok2" into {tok1: dashboard, tok2: scoring}.
func parseTokens(raw string) map[string]string {
	out := make(map[string]string)
	for _, pair := range strings.Split(raw, ",") {
		pair = strings.TrimSpace(pair)
		if pair == "" {
			continue
		}
		label, tok, ok := strings.Cut(pair, ":")
		if !ok || tok == "" {
			continue
		}
		out[strings.TrimSpace(tok)] = strings.TrimSpace(label)
	}
	return out
}
