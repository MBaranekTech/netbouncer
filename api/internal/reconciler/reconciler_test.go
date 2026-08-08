package reconciler

import (
	"sort"
	"testing"
)

func set(members ...string) map[string]struct{} {
	m := make(map[string]struct{}, len(members))
	for _, v := range members {
		m[v] = struct{}{}
	}
	return m
}

func sorted(s []string) []string {
	out := append([]string(nil), s...)
	sort.Strings(out)
	return out
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	a, b = sorted(a), sorted(b)
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestDiffSet(t *testing.T) {
	tests := []struct {
		name    string
		want    map[string]struct{}
		current []string
		add     []string
		rem     []string
	}{
		{"adds only", set("a", "b"), nil, []string{"a", "b"}, nil},
		{"removes only", set(), []string{"a", "b"}, nil, []string{"a", "b"}},
		{"mixed", set("a", "c"), []string{"a", "b"}, []string{"c"}, []string{"b"}},
		{"converged", set("a", "b"), []string{"a", "b"}, nil, nil},
		{"both empty", set(), nil, nil, nil},
	}
	for _, tt := range tests {
		d := diffSet(tt.want, tt.current)
		if !equal(d.Add, tt.add) {
			t.Errorf("%s: Add = %v, want %v", tt.name, d.Add, tt.add)
		}
		if !equal(d.Rem, tt.rem) {
			t.Errorf("%s: Rem = %v, want %v", tt.name, d.Rem, tt.rem)
		}
	}
}
