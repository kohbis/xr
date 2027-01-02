package branch

import (
	"testing"

	wt "github.com/kohbis/xr/internal/worktree"
)

func TestUpstreamColumn(t *testing.T) {
	tests := []struct {
		entry wt.Entry
		want  string
	}{
		{wt.Entry{}, "-"},
		{wt.Entry{Upstream: "origin/feat-x"}, "origin/feat-x"},
		{wt.Entry{Upstream: "origin/feat-x", UpstreamGone: true}, "origin/feat-x (gone)"},
	}
	for _, tt := range tests {
		if got := upstreamColumn(tt.entry); got != tt.want {
			t.Errorf("upstreamColumn(%+v) = %q, want %q", tt.entry, got, tt.want)
		}
	}
}
