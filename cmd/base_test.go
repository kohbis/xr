package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kohbis/xr/internal/config"
	"github.com/kohbis/xr/internal/diff"
	"github.com/kohbis/xr/internal/runner"
)

// setupTaskWorkspace is setupWorktreeWorkspace with a different base branch per
// repository (api: origin/main, web: origin/develop). In both, the base moved
// ahead after feat-x left it, and feat-x has a committed, a staged and an
// unstaged change.
func setupTaskWorkspace(t *testing.T) *config.Config {
	t.Helper()
	cfg := setupWorktreeWorkspace(t)
	root := filepath.Dir(cfg.Path)
	cfg.Repositories[1].Branch = "develop"
	for repo, base := range map[string]string{"api": "main", "web": "develop"} {
		dir := filepath.Join(root, "repos", repo)
		runGit(t, dir, "config", "user.email", "xr@test")
		runGit(t, dir, "config", "user.name", "xr")
		runGit(t, dir, "config", "commit.gpgsign", "false")

		write := func(dir, name, content string) {
			t.Helper()
			if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0644); err != nil {
				t.Fatal(err)
			}
		}
		write(dir, "upstream.txt", "upstream\n")
		runGit(t, dir, "add", ".")
		runGit(t, dir, "commit", "-q", "-m", "upstream")
		runGit(t, dir, "update-ref", "refs/remotes/origin/"+base, "HEAD")

		wt := filepath.Join(root, "worktrees", repo, "feat-x")
		write(wt, "committed.txt", "one\n")
		runGit(t, wt, "add", ".")
		runGit(t, wt, "commit", "-q", "-m", "work")
		write(wt, "staged.txt", "two\n")
		runGit(t, wt, "add", ".")
		write(wt, "committed.txt", "one\nunstaged\n")
	}
	return cfg
}

func TestDiffFromBase_ShowsWholeTaskPerRepositoryBase(t *testing.T) {
	cfg := setupTaskWorkspace(t)

	view, wsDir, filter, err := resolveTargets(t.Context(), cfg, nil, "feat-x")
	if err != nil {
		t.Fatal(err)
	}
	results := diff.GitDiff(t.Context(), view, wsDir, filter, nil, true, 1)
	if len(results) != 2 {
		t.Fatalf("got %d results, want 2: %+v", len(results), results)
	}
	for _, r := range results {
		if r.Error != "" {
			t.Fatalf("%s: %s", r.Repo, r.Error)
		}
		for _, want := range []string{"committed.txt", "staged.txt", "+unstaged"} {
			if !strings.Contains(r.Output, want) {
				t.Errorf("%s: %q missing from:\n%s", r.Repo, want, r.Output)
			}
		}
		if strings.Contains(r.Output, "upstream.txt") {
			t.Errorf("%s: commits made on the base after the branch left it must not show:\n%s", r.Repo, r.Output)
		}
	}

	// git's own arguments still apply.
	results = diff.GitDiff(t.Context(), view, wsDir, filter, []string{"--name-only", "--", "staged.txt"}, true, 1)
	for _, r := range results {
		if r.Error != "" || r.Output != "staged.txt\n" {
			t.Errorf("%s: with arguments = %+v, want only staged.txt", r.Repo, r)
		}
	}
}

func TestDiffFromBase_NoBaseIsReported(t *testing.T) {
	cfg := setupWorktreeWorkspace(t)
	cfg.Repositories[0].Branch = "" // and no origin/HEAD

	view, wsDir, filter, err := resolveTargets(t.Context(), cfg, nil, "feat-x")
	if err != nil {
		t.Fatal(err)
	}
	results := diff.GitDiff(t.Context(), view, wsDir, filter, nil, true, 1)
	if results[0].Error == "" {
		t.Error("api: a repository without a base must fail rather than show a partial diff")
	}
	if results[1].Error != "" {
		t.Errorf("web: error = %q, want none: its local main is the base", results[1].Error)
	}
}

func TestExecRepoBase(t *testing.T) {
	cfg := setupTaskWorkspace(t)
	t.Setenv("XR_REPO_BASE", "stale") // as inside another xr exec

	view, wsDir, filter, err := resolveTargets(t.Context(), cfg, nil, "feat-x")
	if err != nil {
		t.Fatal(err)
	}
	printBase := []string{"sh", "-c", `printf %s "$XR_REPO_BASE"`}
	result, err := runner.Run(t.Context(), view, wsDir, printBase, runner.Options{RepoFilter: filter, Quiet: true})
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"origin/main", "origin/develop"} {
		if got := result.Runs[i].Stdout; got != want {
			t.Errorf("%s: XR_REPO_BASE = %q, want %q", result.Runs[i].Name, got, want)
		}
	}

	// Outside a git repository the command still runs, with an empty base.
	root := filepath.Dir(cfg.Path)
	if err := os.MkdirAll(filepath.Join(root, "plain", "api"), 0755); err != nil {
		t.Fatal(err)
	}
	result, err = runner.Run(t.Context(), cfg, filepath.Join(root, "plain"), printBase, runner.Options{RepoFilter: []string{"api"}, Quiet: true})
	if err != nil {
		t.Fatal(err)
	}
	if run := result.Runs[0]; run.Failed() || run.Stdout != "" {
		t.Errorf("outside a git repository = %+v, want success with an empty base", run)
	}
}
