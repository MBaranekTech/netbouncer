// Package redisstore manages the Redis read model consumed by the edge (nginx/Lua).
//
// Redis holds ONLY currently-active state. It is a rebuildable projection of
// the ClickHouse source of truth; the reconciler converges it via set
// operations. Members are canonical IP strings (model.NormalizeIP) so the edge
// can compare ngx.var.remote_addr directly.
package redisstore

import (
	"context"

	"github.com/redis/go-redis/v9"
)

// Redis key layout (see docs/ARCHITECTURE.md §3).
const (
	KeyBlockedIPs    = "blocked_ips"     // SET: currently blocked IPs (fast path SISMEMBER)
	KeyBlockedRanges = "blocked_ranges"  // SET: currently blocked CIDR ranges — edge rebuilds its matcher on version change
	KeyWhitelistIPs  = "whitelist_ips"   // SET: whitelisted IPs — checked FIRST at the edge
	KeyVersion       = "bouncer:version" // STRING: INCR on every change → edge reloads only then
)

// AllSetKeys are all sets the reconciler manages.
var AllSetKeys = []string{KeyBlockedIPs, KeyBlockedRanges, KeyWhitelistIPs}

// SetDiff is the set of members to add and remove for one Redis key.
type SetDiff struct {
	Add []string
	Rem []string
}

func (d SetDiff) empty() bool { return len(d.Add) == 0 && len(d.Rem) == 0 }

// Store wraps a Redis client.
type Store struct {
	c *redis.Client
}

// New creates a Store.
func New(addr, password string, db int) *Store {
	return &Store{c: redis.NewClient(&redis.Options{
		Addr:     addr,
		Password: password,
		DB:       db,
	})}
}

// Ping checks connectivity.
func (s *Store) Ping(ctx context.Context) error { return s.c.Ping(ctx).Err() }

// Close releases the client.
func (s *Store) Close() error { return s.c.Close() }

// Members returns all members of a set (SMEMBERS).
func (s *Store) Members(ctx context.Context, key string) ([]string, error) {
	return s.c.SMembers(ctx, key).Result()
}

// ApplyDiff applies per-key add/remove operations atomically (MULTI) and bumps
// bouncer:version if anything changed. Returns whether a change was made.
func (s *Store) ApplyDiff(ctx context.Context, diffs map[string]SetDiff) (bool, error) {
	changed := false
	for _, d := range diffs {
		if !d.empty() {
			changed = true
			break
		}
	}
	if !changed {
		return false, nil
	}

	pipe := s.c.TxPipeline()
	for key, d := range diffs {
		if len(d.Add) > 0 {
			pipe.SAdd(ctx, key, toAny(d.Add)...)
		}
		if len(d.Rem) > 0 {
			pipe.SRem(ctx, key, toAny(d.Rem)...)
		}
	}
	pipe.Incr(ctx, KeyVersion)
	_, err := pipe.Exec(ctx)
	return true, err
}

// RemoveFromAll removes value from every managed set (best-effort fast path).
func (s *Store) RemoveFromAll(ctx context.Context, value string) (bool, error) {
	diffs := make(map[string]SetDiff, len(AllSetKeys))
	for _, k := range AllSetKeys {
		diffs[k] = SetDiff{Rem: []string{value}}
	}
	return s.ApplyDiff(ctx, diffs)
}

// Version returns the current bouncer:version counter (0 if unset).
func (s *Store) Version(ctx context.Context) (int64, error) {
	v, err := s.c.Get(ctx, KeyVersion).Int64()
	if err == redis.Nil {
		return 0, nil
	}
	return v, err
}

func toAny(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}
