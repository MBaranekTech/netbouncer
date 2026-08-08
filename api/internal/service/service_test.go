package service

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/netip"
	"testing"
	"time"

	"github.com/acme/netbouncer/api/internal/model"
)

// testService has nil stores: only validation paths that return before touching
// ClickHouse/Redis may be exercised here. Anything deeper belongs in
// integration tests against real stores.
//
// All inputs use SourceDashboard — automatic sources hit the kill-switch lookup
// (a store call) before validation.
func testService() *Service {
	return New(nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func TestUpsertBlockValidation(t *testing.T) {
	svc := testService()
	ctx := context.Background()
	from := time.Now()
	to := from.Add(-time.Hour) // to < from

	tests := []struct {
		name string
		in   model.BlockUpsert
	}{
		{"action unblocked rejected", model.BlockUpsert{Value: "1.2.3.4", Action: model.ActionUnblocked, Source: model.SourceDashboard}},
		{"action challenged rejected (not supported yet)", model.BlockUpsert{Value: "1.2.3.4", Action: "challenged", Source: model.SourceDashboard}},
		{"invalid value", model.BlockUpsert{Value: "not-an-ip", Source: model.SourceDashboard}},
		{"CIDR rejected", model.BlockUpsert{Value: "10.0.0.0/8", Source: model.SourceDashboard}},
		{"window inverted", model.BlockUpsert{
			Value: "1.2.3.4", Source: model.SourceDashboard,
			BlockFrom: &from, BlockTo: &to,
		}},
	}
	for _, tt := range tests {
		_, err := svc.UpsertBlock(ctx, tt.in, "test")
		if err == nil {
			t.Errorf("%s: expected validation error, got nil", tt.name)
			continue
		}
		if !errors.Is(err, ErrBadInput) {
			t.Errorf("%s: error should wrap ErrBadInput, got %v", tt.name, err)
		}
	}
}

func TestWhitelistValidation(t *testing.T) {
	svc := testService()
	if _, err := svc.AddWhitelist(context.Background(), model.WhitelistUpsert{Value: "garbage"}, "test"); !errors.Is(err, ErrBadInput) {
		t.Errorf("expected ErrBadInput for invalid whitelist value, got %v", err)
	}
	if err := svc.DeleteWhitelist(context.Background(), "10.0.0.0/8", "test"); !errors.Is(err, ErrBadInput) {
		t.Errorf("expected ErrBadInput for CIDR whitelist delete, got %v", err)
	}
}

func TestPlanRangeSync(t *testing.T) {
	now := time.Date(2026, 7, 28, 12, 0, 0, 0, time.UTC)
	src := model.SourceSpamhausDrop
	activeEntry := func(cidr, sblid string) model.RangeEntry {
		return model.RangeEntry{CIDR: cidr, Source: src, Reason: map[string]any{"sblid": sblid}, CreatedAt: now.Add(-time.Hour), Active: true}
	}

	desired := map[string]map[string]any{
		"1.10.16.0/20":  {"sblid": "SBL256894"}, // unchanged → no row
		"2.56.192.0/22": {"sblid": "SBL999999"}, // reason changed → refresh row, no redis diff
		"5.6.7.0/24":    {"sblid": "SBL111111"}, // new → blocked row + add
	}
	active := []model.RangeEntry{
		activeEntry("1.10.16.0/20", "SBL256894"),
		activeEntry("2.56.192.0/22", "SBL469371"),
		activeEntry("9.9.9.0/24", "SBL222222"), // gone from feed → deleted row + rem
	}

	rows, add, rem := planRangeSync(now, src, desired, active)

	if len(rows) != 3 {
		t.Fatalf("rows = %d, want 3 (add + refresh + delete)", len(rows))
	}
	if len(add) != 1 || add[0] != "5.6.7.0/24" {
		t.Errorf("add = %v, want [5.6.7.0/24]", add)
	}
	if len(rem) != 1 || rem[0] != "9.9.9.0/24" {
		t.Errorf("rem = %v, want [9.9.9.0/24]", rem)
	}
	byCIDR := map[string]model.RangeEntry{}
	for _, r := range rows {
		byCIDR[r.CIDR] = r
		if !r.CreatedAt.Equal(now) || r.Source != src {
			t.Errorf("row %s: created_at/source not stamped", r.CIDR)
		}
	}
	if _, ok := byCIDR["1.10.16.0/20"]; ok {
		t.Error("unchanged range must not produce a row")
	}
	if r := byCIDR["2.56.192.0/22"]; r.Deleted || r.Reason["sblid"] != "SBL999999" {
		t.Errorf("refresh row wrong: %+v", r)
	}
	if r := byCIDR["9.9.9.0/24"]; !r.Deleted || r.Reason["sblid"] != "SBL222222" {
		t.Errorf("delete row must carry deleted=true and the old reason: %+v", r)
	}
}

func TestPlanRangeSyncConverged(t *testing.T) {
	now := time.Now()
	desired := map[string]map[string]any{"1.10.16.0/20": {"sblid": "SBL1"}}
	active := []model.RangeEntry{{CIDR: "1.10.16.0/20", Source: model.SourceSpamhausDrop, Reason: map[string]any{"sblid": "SBL1"}, CreatedAt: now.Add(-time.Hour), Active: true}}
	rows, add, rem := planRangeSync(now, model.SourceSpamhausDrop, desired, active)
	if len(rows) != 0 || len(add) != 0 || len(rem) != 0 {
		t.Errorf("converged snapshot produced work: rows=%v add=%v rem=%v", rows, add, rem)
	}
}

func TestPlanRangeSyncReassertsOldRows(t *testing.T) {
	// An active range whose latest row is older than RangeRefreshAfter gets a
	// fresh row even when nothing changed — this is what keeps the DDL's
	// 1-year TTL from silently unblocking long-listed ranges.
	now := time.Now()
	desired := map[string]map[string]any{"1.10.16.0/20": {"sblid": "SBL1"}}
	active := []model.RangeEntry{{
		CIDR: "1.10.16.0/20", Source: model.SourceSpamhausDrop,
		Reason:    map[string]any{"sblid": "SBL1"},
		CreatedAt: now.Add(-RangeRefreshAfter - time.Hour), Active: true,
	}}
	rows, add, rem := planRangeSync(now, model.SourceSpamhausDrop, desired, active)
	if len(rows) != 1 || rows[0].Deleted || !rows[0].CreatedAt.Equal(now) {
		t.Fatalf("expected one re-assert row stamped now, got %+v", rows)
	}
	if len(add) != 0 || len(rem) != 0 {
		t.Errorf("re-assert must not touch Redis membership: add=%v rem=%v", add, rem)
	}
}

func TestCheckFeedPrefix(t *testing.T) {
	// A single over-broad line from a compromised feed would block the whole
	// internet — these must never be accepted.
	for _, cidr := range []string{"0.0.0.0/0", "10.0.0.0/7", "::/0", "2000::/18"} {
		if err := checkFeedPrefix(cidr); !errors.Is(err, ErrImplausibleSnapshot) {
			t.Errorf("checkFeedPrefix(%q) = %v, want ErrImplausibleSnapshot", cidr, err)
		}
	}
	// Real DROP data reaches /12 (v4) and /29 (v6); those must pass.
	for _, cidr := range []string{"1.10.16.0/20", "5.134.128.0/12", "2001:678:254::/48", "2a06:e480::/29"} {
		if err := checkFeedPrefix(cidr); err != nil {
			t.Errorf("checkFeedPrefix(%q) = %v, want nil", cidr, err)
		}
	}
}

func TestValidateManualRange(t *testing.T) {
	// Normalizes to the masked network address, same canonical form the feed
	// uses — one spelling per range so latest-row grouping and Redis members
	// stay consistent.
	for in, want := range map[string]string{
		"1.10.16.5/20":       "1.10.16.0/20",
		"2001:678:254::1/48": "2001:678:254::/48",
		"192.168.1.0/24":     "192.168.1.0/24",
	} {
		got, err := validateManualRange(in)
		if err != nil || got != want {
			t.Errorf("validateManualRange(%q) = (%q, %v), want (%q, nil)", in, got, err, want)
		}
	}
	// Fat fingers get the same breadth floor as a broken feed, but reported
	// as bad input (400), not an implausible snapshot.
	for _, in := range []string{"0.0.0.0/0", "10.0.0.0/7", "::/0", "2000::/18", "not-a-cidr", "1.2.3.4"} {
		if _, err := validateManualRange(in); !errors.Is(err, ErrBadInput) {
			t.Errorf("validateManualRange(%q) = %v, want ErrBadInput", in, err)
		}
	}
	// Exactly at the floor is allowed.
	for _, in := range []string{"10.0.0.0/8", "2000::/19"} {
		if _, err := validateManualRange(in); err != nil {
			t.Errorf("validateManualRange(%q) = %v, want nil", in, err)
		}
	}
}

func TestReasonLessDeduplicatesDeterministically(t *testing.T) {
	// 62.60.226.0/24 really is listed twice in DROP with different SBL ids;
	// the stored reason must not depend on the order of the two lines.
	lower := map[string]any{"sblid": "SBL100000"}
	higher := map[string]any{"sblid": "SBL200000"}
	if !reasonLess(lower, higher) || reasonLess(higher, lower) {
		t.Error("reasonLess must order by sblid")
	}
}

func TestReasonsEqual(t *testing.T) {
	if !reasonsEqual(map[string]any{"a": "1", "b": "2"}, map[string]any{"b": "2", "a": "1"}) {
		t.Error("key order must not matter")
	}
	if reasonsEqual(map[string]any{"a": "1"}, map[string]any{"a": "2"}) {
		t.Error("different values must differ")
	}
	if !reasonsEqual(nil, map[string]any{}) {
		t.Error("nil and empty must be equal")
	}
}

func TestMatchRange(t *testing.T) {
	ranges := []model.RangeEntry{
		{CIDR: "1.10.0.0/16", Source: model.SourceSpamhausDrop},
		{CIDR: "1.10.16.0/20", Source: model.SourceSpamhausDrop},
		{CIDR: "2001:db8::/32", Source: model.SourceSpamhausDrop},
	}
	addr := netip.MustParseAddr

	// longest prefix wins
	if m := matchRange(addr("1.10.16.1"), ranges, false); m == nil || m.CIDR != "1.10.16.0/20" {
		t.Errorf("longest-prefix match = %v", m)
	}
	if m := matchRange(addr("1.10.200.1"), ranges, false); m == nil || m.CIDR != "1.10.0.0/16" {
		t.Errorf("broader match = %v", m)
	}
	if m := matchRange(addr("2001:db8:1::1"), ranges, false); m == nil || m.CIDR != "2001:db8::/32" {
		t.Errorf("v6 match = %v", m)
	}
	if m := matchRange(addr("8.8.8.8"), ranges, false); m != nil {
		t.Errorf("no-match returned %v", m)
	}
	// family mismatch must never match
	if m := matchRange(addr("::1"), ranges[:2], false); m != nil {
		t.Errorf("v6 addr matched v4 range: %v", m)
	}
	// kill switch drops automatic ranges
	if m := matchRange(addr("1.10.16.1"), ranges, true); m != nil {
		t.Errorf("kill switch must skip automatic ranges, got %v", m)
	}
	// v4-mapped input (defensive — normalizeIP yields dotted quad already)
	if m := matchRange(addr("::ffff:1.10.16.1"), ranges, false); m == nil || m.CIDR != "1.10.16.0/20" {
		t.Errorf("v4-mapped match = %v", m)
	}
}

func TestPaginate(t *testing.T) {
	items := []int{1, 2, 3, 4, 5}
	tests := []struct {
		name          string
		offset, limit int
		want          []int
	}{
		{"first page", 0, 2, []int{1, 2}},
		{"middle", 2, 2, []int{3, 4}},
		{"tail shorter than limit", 4, 10, []int{5}},
		{"offset beyond end", 10, 2, []int{}},
		{"negative offset", -3, 2, []int{1, 2}},
		{"zero limit = all", 0, 0, []int{1, 2, 3, 4, 5}},
	}
	for _, tt := range tests {
		got := paginate(items, tt.offset, tt.limit)
		if len(got) != len(tt.want) {
			t.Errorf("%s: paginate = %v, want %v", tt.name, got, tt.want)
			continue
		}
		for i := range got {
			if got[i] != tt.want[i] {
				t.Errorf("%s: paginate = %v, want %v", tt.name, got, tt.want)
				break
			}
		}
	}
}
