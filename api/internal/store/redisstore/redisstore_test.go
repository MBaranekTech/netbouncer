package redisstore

import (
	"context"
	"testing"

	"github.com/alicebob/miniredis/v2"
)

func newTestStore(t *testing.T) (*Store, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	s := New(mr.Addr(), "", 0)
	t.Cleanup(func() { _ = s.Close() })
	return s, mr
}

func isMember(t *testing.T, mr *miniredis.Miniredis, key, value string) bool {
	t.Helper()
	ok, err := mr.SIsMember(key, value)
	if err != nil {
		// Missing key counts as "not a member".
		return false
	}
	return ok
}

func TestApplyDiffAndVersion(t *testing.T) {
	s, mr := newTestStore(t)
	ctx := context.Background()

	// Fresh store: version reads as 0.
	if v, err := s.Version(ctx); err != nil || v != 0 {
		t.Fatalf("initial Version = %d, %v; want 0, nil", v, err)
	}

	// Empty diff is a no-op and must not bump the version.
	changed, err := s.ApplyDiff(ctx, map[string]SetDiff{KeyBlockedIPs: {}})
	if err != nil || changed {
		t.Fatalf("empty diff: changed=%v err=%v; want false, nil", changed, err)
	}
	if v, _ := s.Version(ctx); v != 0 {
		t.Fatalf("version after empty diff = %d, want 0", v)
	}

	// Adds land in the right sets and bump the version once.
	changed, err = s.ApplyDiff(ctx, map[string]SetDiff{
		KeyBlockedIPs:   {Add: []string{"1.2.3.4", "5.6.7.8"}},
		KeyWhitelistIPs: {Add: []string{"9.9.9.9"}},
	})
	if err != nil || !changed {
		t.Fatalf("add diff: changed=%v err=%v", changed, err)
	}
	if !isMember(t, mr, KeyBlockedIPs, "1.2.3.4") || !isMember(t, mr, KeyWhitelistIPs, "9.9.9.9") {
		t.Fatal("added members missing")
	}
	if v, _ := s.Version(ctx); v != 1 {
		t.Fatalf("version = %d, want 1", v)
	}

	// Removes take members out and bump the version again.
	changed, err = s.ApplyDiff(ctx, map[string]SetDiff{
		KeyBlockedIPs: {Rem: []string{"1.2.3.4"}},
	})
	if err != nil || !changed {
		t.Fatalf("rem diff: changed=%v err=%v", changed, err)
	}
	if isMember(t, mr, KeyBlockedIPs, "1.2.3.4") {
		t.Fatal("member should have been removed")
	}
	if !isMember(t, mr, KeyBlockedIPs, "5.6.7.8") {
		t.Fatal("unrelated member should remain")
	}
	if v, _ := s.Version(ctx); v != 2 {
		t.Fatalf("version = %d, want 2", v)
	}
}

func TestRemoveFromAll(t *testing.T) {
	s, mr := newTestStore(t)
	ctx := context.Background()

	for _, key := range AllSetKeys {
		_, _ = mr.SAdd(key, "9.9.9.9")
	}
	changed, err := s.RemoveFromAll(ctx, "9.9.9.9")
	if err != nil || !changed {
		t.Fatalf("RemoveFromAll: changed=%v err=%v", changed, err)
	}
	for _, key := range AllSetKeys {
		if isMember(t, mr, key, "9.9.9.9") {
			t.Errorf("value still present in %s", key)
		}
	}
}

func TestMembers(t *testing.T) {
	s, mr := newTestStore(t)
	_, _ = mr.SAdd(KeyBlockedIPs, "1.1.1.1", "2.2.2.2")

	got, err := s.Members(context.Background(), KeyBlockedIPs)
	if err != nil || len(got) != 2 {
		t.Fatalf("Members = %v, %v", got, err)
	}
	// Missing key yields an empty set, not an error.
	got, err = s.Members(context.Background(), KeyWhitelistIPs)
	if err != nil || len(got) != 0 {
		t.Fatalf("Members(missing) = %v, %v", got, err)
	}
}
