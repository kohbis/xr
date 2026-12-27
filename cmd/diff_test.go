package cmd

import (
	"testing"
	"time"

	"github.com/kohbis/xr/internal/diff"
	"github.com/kohbis/xr/internal/output"
)

func TestScanRepoResult(t *testing.T) {
	tests := []struct {
		name       string
		matches    int
		errMsg     string
		okStatus   string
		wantStatus string
	}{
		{name: "pattern with matches", matches: 3, okStatus: "matched", wantStatus: "matched"},
		{name: "history with matches", matches: 3, okStatus: "ok", wantStatus: "ok"},
		{name: "pattern without matches", okStatus: "matched", wantStatus: "no_matches"},
		{name: "history without matches", okStatus: "ok", wantStatus: "no_matches"},
		// An error wins over the match count it left behind.
		{name: "error outranks matches", matches: 2, errMsg: "git log: boom", okStatus: "ok", wantStatus: output.StatusFailed},
		{name: "error without matches", errMsg: "scan failed", okStatus: "matched", wantStatus: output.StatusFailed},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := scanRepoResult("api", tt.matches, tt.errMsg, tt.okStatus, 5*time.Millisecond)
			if got.Name != "api" {
				t.Errorf("scanRepoResult() name = %q, want api", got.Name)
			}
			if got.Status != tt.wantStatus {
				t.Errorf("scanRepoResult() status = %q, want %q", got.Status, tt.wantStatus)
			}
			if got.Error != tt.errMsg {
				t.Errorf("scanRepoResult() error = %q, want %q", got.Error, tt.errMsg)
			}
			if got.DurationMS == nil || *got.DurationMS != 5 {
				t.Errorf("scanRepoResult() duration_ms = %v, want 5", got.DurationMS)
			}
			if got.Metrics["matches"] != tt.matches {
				t.Errorf("scanRepoResult() matches = %d, want %d", got.Metrics["matches"], tt.matches)
			}
		})
	}
}

func TestFileRepoResults(t *testing.T) {
	got := fileRepoResults([]diff.RepoTiming{
		{Repo: "good", Duration: time.Millisecond},
	})
	if got[0].Status != "ok" || got[0].Error != "" || got[0].DurationMS == nil {
		t.Errorf("good = %+v, want ok with a duration and no error", got[0])
	}
}

func TestGitDiffResult(t *testing.T) {
	got := gitDiffResult([]diff.GitDiffResult{
		{Repo: "api", Output: "+x\n", Changed: true, Duration: time.Millisecond},
		{Repo: "web", Stderr: "warning: x\n", Duration: time.Millisecond},
		{Repo: "lib", Stderr: "fatal: boom\n", Error: "git diff: exit status 128", Duration: time.Millisecond},
	})
	for i, want := range []string{"changed", "unchanged", output.StatusFailed} {
		r := got.Repos[i]
		if r.Status != want {
			t.Errorf("%s: status = %q, want %q", r.Name, r.Status, want)
		}
		if r.DurationMS == nil {
			t.Errorf("%s: duration_ms absent although it was scanned", r.Name)
		}
	}
	if got.Repos[2].Error == "" {
		t.Error("lib: error missing from its repos entry")
	}
	if s := got.Summary; s["repos"] != 3 || s["changed"] != 1 || s["failed"] != 1 {
		t.Errorf("summary = %v, want repos 3, changed 1, failed 1", s)
	}
}
