package worktree

import (
	"testing"
	"time"

	wt "github.com/kohbis/xr/internal/worktree"
)

func TestJSONResultDuration(t *testing.T) {
	d := 40 * time.Microsecond
	result := &wt.Result{Outcomes: []wt.Outcome{
		{Repo: "api", Branch: "feat", Status: wt.StatusRemoved, Duration: &d},
		{Repo: "web", Branch: "feat", Status: wt.StatusSkipped, Detail: "not finished", Duration: &d},
		{Repo: "lib", Branch: "feat", Status: wt.StatusSkipped, Detail: "no duration recorded"},
	}}

	repos := jsonResult("worktree prune", result).Repos
	if repos[0].DurationMS == nil || *repos[0].DurationMS != 0 {
		t.Errorf("api duration_ms = %v, want 0 present", repos[0].DurationMS)
	}
	if repos[1].DurationMS == nil {
		t.Error("web duration_ms absent for a skipped outcome that was timed")
	}
	if repos[2].DurationMS != nil {
		t.Errorf("lib duration_ms = %v, want absent without a recorded duration", *repos[2].DurationMS)
	}
}
