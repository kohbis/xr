package cmd

import (
	"testing"
	"time"
)

func TestSearchRepoResults(t *testing.T) {
	got := searchRepoResults([]searchedRepo{
		{name: "hit", took: time.Millisecond},
		{name: "miss", took: time.Millisecond},
		{name: "broken", took: time.Millisecond, err: "boom"},
	}, map[string]int{"hit": 3})

	if len(got) != 3 {
		t.Fatalf("got %d entries, want every searched repository: %+v", len(got), got)
	}
	want := []struct {
		name, status string
		matches      *int
	}{
		{"hit", "matched", intPtr(3)},
		{"miss", "no_matches", intPtr(0)},
		{"broken", "failed", nil},
	}
	for i, w := range want {
		r := got[i]
		if r.Name != w.name || r.Status != w.status {
			t.Errorf("entry %d = %s/%s, want %s/%s", i, r.Name, r.Status, w.name, w.status)
		}
		if r.DurationMS == nil {
			t.Errorf("%s: duration_ms absent although it was searched", r.Name)
		}
		m, has := r.Metrics["matches"]
		if has != (w.matches != nil) || (has && m != *w.matches) {
			t.Errorf("%s: metrics = %v, want matches %v", r.Name, r.Metrics, w.matches)
		}
	}
	if got[2].Error != "boom" {
		t.Errorf("broken error = %q, want boom", got[2].Error)
	}
}

func intPtr(n int) *int { return &n }
