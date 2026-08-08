package model

import (
	"testing"
	"time"
)

func TestNormalizeIP(t *testing.T) {
	tests := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{"1.2.3.4", "1.2.3.4", false},
		// IPv4-mapped IPv6 — the form ClickHouse's IPv6 column returns for
		// IPv4 — must normalize back to the dotted quad the edge compares.
		{"::ffff:1.2.3.4", "1.2.3.4", false},
		{"2001:db8::1", "2001:db8::1", false},
		// non-canonical IPv6 spellings collapse to RFC 5952
		{"2001:0db8:0000:0000:0000:0000:0000:0001", "2001:db8::1", false},
		{"::1", "::1", false},
		{"not-an-ip", "", true},
		{"1.2.3", "", true},
		// CIDR ranges are not supported by the schema
		{"10.0.0.0/8", "", true},
		{"", "", true},
	}
	for _, tt := range tests {
		got, err := NormalizeIP(tt.in)
		if (err != nil) != tt.wantErr {
			t.Errorf("NormalizeIP(%q) error = %v, wantErr %v", tt.in, err, tt.wantErr)
			continue
		}
		if got != tt.want {
			t.Errorf("NormalizeIP(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestNormalizeCIDR(t *testing.T) {
	tests := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{"1.10.16.0/20", "1.10.16.0/20", false},
		// host bits are cleared — the network address is canonical
		{"1.2.3.4/24", "1.2.3.0/24", false},
		// IPv4-mapped IPv6 prefixes normalize to the IPv4 form
		{"::ffff:1.2.3.0/120", "1.2.3.0/24", false},
		{"2001:db8::/32", "2001:db8::/32", false},
		// non-canonical IPv6 spellings collapse to RFC 5952
		{"2001:0db8:0000::/32", "2001:db8::/32", false},
		// plain IPs belong to block_log, not blocked_ranges
		{"1.2.3.4", "", true},
		{"2001:db8::1", "", true},
		{"10.0.0.0/33", "", true},
		{"not-a-cidr/8", "", true},
		{"", "", true},
	}
	for _, tt := range tests {
		got, err := NormalizeCIDR(tt.in)
		if (err != nil) != tt.wantErr {
			t.Errorf("NormalizeCIDR(%q) error = %v, wantErr %v", tt.in, err, tt.wantErr)
			continue
		}
		if got != tt.want {
			t.Errorf("NormalizeCIDR(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestActiveAt(t *testing.T) {
	now := time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC)
	hour := time.Hour
	entry := func(action Action, from, to time.Time) BlockEntry {
		return BlockEntry{Action: action, BlockFrom: from, BlockTo: to}
	}

	tests := []struct {
		name string
		e    BlockEntry
		want bool
	}{
		{"blocked inside window", entry(ActionBlocked, now.Add(-hour), now.Add(hour)), true},
		{"blocked before window", entry(ActionBlocked, now.Add(hour), now.Add(2*hour)), false},
		{"blocked after window", entry(ActionBlocked, now.Add(-2*hour), now.Add(-hour)), false},
		// The latest row being "unblocked" always wins, even if its window
		// still covers now — an unblocked IP must never resurrect.
		{"unblocked inside window", entry(ActionUnblocked, now.Add(-hour), now.Add(hour)), false},
		// window bounds are inclusive
		{"exactly at from", entry(ActionBlocked, now, now.Add(hour)), true},
		{"exactly at to", entry(ActionBlocked, now.Add(-hour), now), true},
	}
	for _, tt := range tests {
		if got := tt.e.ActiveAt(now); got != tt.want {
			t.Errorf("%s: ActiveAt = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestActionValidForUpsert(t *testing.T) {
	if !ActionBlocked.ValidForUpsert() {
		t.Error("blocked must be a valid upsert action")
	}
	// unblocking goes through DELETE, never an upsert
	if ActionUnblocked.ValidForUpsert() {
		t.Error("unblocked must not be a valid upsert action")
	}
	if Action("challenged").ValidForUpsert() {
		t.Error("challenged is not supported yet")
	}
}

func TestSource(t *testing.T) {
	for _, s := range []Source{SourceDashboard, SourceScoring} {
		if !s.Valid() {
			t.Errorf("Source %q should be valid", s)
		}
	}
	if Source("robot").Valid() || Source("").Valid() {
		t.Error("unexpected valid Source")
	}
	// feed rows are written only by the in-process syncer, never by clients
	if SourceSpamhausDrop.Valid() {
		t.Error("spamhaus_drop must not be a valid client-upsert source")
	}
	// only manual dashboard writes bypass the kill switch
	if SourceDashboard.Automatic() {
		t.Error("dashboard must not be automatic")
	}
	if !SourceScoring.Automatic() {
		t.Error("scoring must be automatic")
	}
	if !SourceSpamhausDrop.Automatic() {
		t.Error("spamhaus_drop must be automatic (kill-switch subject)")
	}
}
