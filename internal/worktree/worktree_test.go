package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kohbis/xr/internal/config"
	"github.com/kohbis/xr/internal/github"
)

func testConfig() *config.Config {
	return &config.Config{
		Workspace: "./repos",
		Worktrees: "./worktrees",
		Repositories: []config.Repository{
			{Name: "api", Path: "api", Type: config.RepoTypeClone, Branch: "main"},
			{Name: "web", Path: "nested/web", Type: config.RepoTypeClone},
		},
	}
}

func TestPathFor(t *testing.T) {
	m := New("/ws", testConfig())

	tests := []struct {
		name   string
		repo   config.Repository
		branch string
		want   string
	}{
		{"simple branch", m.Config.Repositories[0], "feat-x", filepath.Join("/ws", "worktrees", "api", "feat-x")},
		{"nested branch", m.Config.Repositories[0], "feature/foo", filepath.Join("/ws", "worktrees", "api", "feature", "foo")},
		{"nested repo path", m.Config.Repositories[1], "feat-x", filepath.Join("/ws", "worktrees", "nested", "web", "feat-x")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := m.PathFor(tt.repo, tt.branch); got != tt.want {
				t.Errorf("PathFor() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSelectRepos(t *testing.T) {
	m := New("/ws", &config.Config{Repositories: []config.Repository{
		{Name: "api", Tags: []string{"backend", "go"}},
		{Name: "web", Tags: []string{"frontend"}},
		{Name: "lib", Tags: []string{"backend"}},
	}})

	tests := []struct {
		name    string
		repos   []string
		tags    []string
		want    []string
		wantErr bool
	}{
		{name: "no filter", want: []string{"api", "web", "lib"}},
		{name: "repo only, in the given order", repos: []string{"lib", "api"}, want: []string{"lib", "api"}},
		{name: "repeated repo listed once", repos: []string{"api", "api"}, want: []string{"api"}},
		{name: "tag only", tags: []string{"backend"}, want: []string{"api", "lib"}},
		{name: "any of several tags", tags: []string{"go", "frontend"}, want: []string{"api", "web"}},
		{name: "repo and tag must both match", repos: []string{"web", "api"}, tags: []string{"backend"}, want: []string{"api"}},
		{name: "named repo without the tag", repos: []string{"web"}, tags: []string{"backend"}, want: []string{}},
		{name: "unknown tag", tags: []string{"nope"}, want: []string{}},
		{name: "unknown repo", repos: []string{"nope"}, wantErr: true},
		{name: "unknown repo is an error even with a tag", repos: []string{"typo"}, tags: []string{"backend"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := m.SelectRepos(tt.repos, tt.tags)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("SelectRepos() = %v, want an error", got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			names := []string{}
			for _, r := range got {
				names = append(names, r.Name)
			}
			if !slices.Equal(names, tt.want) {
				t.Errorf("SelectRepos() = %v, want %v", names, tt.want)
			}
		})
	}
}

func TestValidateBranch(t *testing.T) {
	tests := []struct {
		branch  string
		wantErr bool
	}{
		{"feat-x", false},
		{"feature/foo", false},
		{"release/2024/01", false},
		{"", true},
		{"   ", true},
		{"../escape", true},
		{"feature/../../escape", true},
		{"/absolute", true},
		{"~/home", true},
		{"trailing/", true},
		{"-force", true},
	}

	for _, tt := range tests {
		t.Run(tt.branch, func(t *testing.T) {
			err := validateBranch(tt.branch)
			if (err != nil) != tt.wantErr {
				t.Errorf("validateBranch(%q) error = %v, wantErr = %v", tt.branch, err, tt.wantErr)
			}
		})
	}
}

func TestMatchBranch(t *testing.T) {
	tests := []struct {
		name    string
		pattern string
		branch  string
		want    bool
		wantErr bool
	}{
		{"empty pattern matches all", "", "feat-x", true, false},
		{"empty pattern matches detached", "", "", true, false},
		{"exact match", "feat-x", "feat-x", true, false},
		{"glob match", "feat-x*", "feat-x-part2", true, false},
		{"no match", "feat-x*", "bugfix", false, false},
		{"pattern skips detached", "feat-x*", "", false, false},
		{"invalid pattern", "[", "feat-x", false, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := matchBranch(tt.pattern, tt.branch)
			if (err != nil) != tt.wantErr {
				t.Fatalf("matchBranch() error = %v, wantErr = %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("matchBranch(%q, %q) = %v, want %v", tt.pattern, tt.branch, got, tt.want)
			}
		})
	}
}

func TestList_InvalidPatternIsReportedWithoutWorktrees(t *testing.T) {
	m := New("/ws", testConfig())

	// No repository exists on disk, so nothing can match — the malformed
	// pattern must still be reported instead of silently returning nothing.
	if _, err := m.List(t.Context(), m.Config.Repositories, "["); err == nil {
		t.Error("List() with malformed pattern error = nil, want error")
	}
}

func TestRemoveEmptyDirs(t *testing.T) {
	root := t.TempDir()
	leaf := filepath.Join(root, "api", "feature", "foo")
	if err := os.MkdirAll(leaf, 0755); err != nil {
		t.Fatal(err)
	}

	removeEmptyDirs(root, leaf)

	if _, err := os.Stat(filepath.Join(root, "api")); !os.IsNotExist(err) {
		t.Errorf("empty parents were not removed: %v", err)
	}
	if _, err := os.Stat(root); err != nil {
		t.Errorf("root was removed: %v", err)
	}
}

func TestRemoveEmptyDirs_StopsAtNonEmpty(t *testing.T) {
	root := t.TempDir()
	leaf := filepath.Join(root, "api", "feature", "foo")
	if err := os.MkdirAll(leaf, 0755); err != nil {
		t.Fatal(err)
	}
	sibling := filepath.Join(root, "api", "feature", "bar")
	if err := os.MkdirAll(sibling, 0755); err != nil {
		t.Fatal(err)
	}

	removeEmptyDirs(root, leaf)

	if _, err := os.Stat(sibling); err != nil {
		t.Errorf("sibling worktree directory was removed: %v", err)
	}
	if _, err := os.Stat(leaf); !os.IsNotExist(err) {
		t.Errorf("empty leaf was not removed: %v", err)
	}
}

// --- integration tests against a real git repository ---

func setupRepo(t *testing.T) (*Manager, config.Repository) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not in PATH")
	}

	root := t.TempDir()
	initGitRepo(t, filepath.Join(root, "repos", "api"))

	cfg := &config.Config{
		Workspace: "./repos",
		Worktrees: "./worktrees",
		Repositories: []config.Repository{
			{Name: "api", Path: "api", Type: config.RepoTypeClone},
		},
	}
	return New(root, cfg), cfg.Repositories[0]
}

// initGitRepo creates a git repository with one commit at dir.
func initGitRepo(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "init")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("git init unavailable: %v\n%s", err, out)
	}
	runGit(t, dir, "config", "user.email", "xr@test")
	runGit(t, dir, "config", "user.name", "xr")
	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("hello\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", "f.txt")
	runGit(t, dir, "commit", "-m", "init", "--no-gpg-sign")
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
}

func TestAddListRemove(t *testing.T) {
	m, repo := setupRepo(t)
	repos := []config.Repository{repo}

	result, err := m.Add(t.Context(), "feature/foo", repos, AddOptions{Create: true})
	if err != nil {
		t.Fatalf("Add() error = %v", err)
	}
	if got := result.Outcomes[0]; got.Status != StatusCreated {
		t.Fatalf("Add() outcome = %+v, want status %q", got, StatusCreated)
	}

	wantPath := m.PathFor(repo, "feature/foo")
	if _, err := os.Stat(filepath.Join(wantPath, "f.txt")); err != nil {
		t.Fatalf("worktree was not checked out at %s: %v", wantPath, err)
	}

	entries, err := m.List(t.Context(), repos, "")
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("len(List()) = %d, want 1 (main worktree must be excluded)", len(entries))
	}
	if entries[0].Branch != "feature/foo" || entries[0].Repo != "api" {
		t.Errorf("List() = %+v, want api/feature/foo", entries[0])
	}

	filtered, err := m.List(t.Context(), repos, "feature/*")
	if err != nil {
		t.Fatalf("List(pattern) error = %v", err)
	}
	if len(filtered) != 1 {
		t.Errorf("len(List(\"feature/*\")) = %d, want 1", len(filtered))
	}
	none, err := m.List(t.Context(), repos, "bugfix*")
	if err != nil {
		t.Fatalf("List(pattern) error = %v", err)
	}
	if len(none) != 0 {
		t.Errorf("len(List(\"bugfix*\")) = %d, want 0", len(none))
	}

	removeResult := m.Remove(t.Context(), entries, RemoveOptions{})
	if removeResult.Outcomes[0].Duration == nil {
		t.Error("Remove() outcome has no duration although git ran")
	}
	if got := removeResult.Outcomes[0]; got.Status != StatusRemoved {
		t.Fatalf("Remove() outcome = %+v, want status %q", got, StatusRemoved)
	}
	if _, err := os.Stat(wantPath); !os.IsNotExist(err) {
		t.Errorf("worktree directory still present: %v", err)
	}
	// The intermediate "feature" directory of the nested branch must be gone too.
	if _, err := os.Stat(filepath.Join(m.WorktreesDir(), "api")); !os.IsNotExist(err) {
		t.Errorf("empty parent directories were not cleaned up: %v", err)
	}
}

// addEntry creates a worktree for branch in repo and returns its List entry.
func addEntry(t *testing.T, m *Manager, repo config.Repository, branch string) Entry {
	t.Helper()
	repos := []config.Repository{repo}
	if _, err := m.Add(t.Context(), branch, repos, AddOptions{Create: true}); err != nil {
		t.Fatalf("Add() error = %v", err)
	}
	entries, err := m.List(t.Context(), repos, branch)
	if err != nil || len(entries) != 1 {
		t.Fatalf("List(%q) = %+v, %v; want one entry", branch, entries, err)
	}
	return entries[0]
}

func branchExists(t *testing.T, dir, branch string) bool {
	t.Helper()
	cmd := exec.Command("git", "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	cmd.Dir = dir
	return cmd.Run() == nil
}

func TestRemove_DeleteBranch(t *testing.T) {
	m, repo := setupRepo(t)
	dir, err := m.RepoDir(repo)
	if err != nil {
		t.Fatal(err)
	}
	entry := addEntry(t, m, repo, "feat-merged")

	result := m.Remove(t.Context(), []Entry{entry}, RemoveOptions{DeleteBranch: true})
	got := result.Outcomes[0]
	if got.Status != StatusRemoved || !got.BranchDeleted {
		t.Fatalf("Remove() outcome = %+v, want removed with the branch deleted", got)
	}
	if _, err := os.Stat(entry.Path); !os.IsNotExist(err) {
		t.Errorf("worktree directory still present: %v", err)
	}
	if branchExists(t, dir, "feat-merged") {
		t.Error("branch feat-merged still exists")
	}
}

// A commit made after List is work nobody judged finished, so the branch
// stays even though the worktree is gone.
func TestRemove_DeleteBranchKeepsMovedBranch(t *testing.T) {
	m, repo := setupRepo(t)
	dir, err := m.RepoDir(repo)
	if err != nil {
		t.Fatal(err)
	}
	entry := addEntry(t, m, repo, "feat-merged")
	if err := os.WriteFile(filepath.Join(entry.Path, "later.txt"), []byte("later\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGit(t, entry.Path, "add", "later.txt")
	runGit(t, entry.Path, "commit", "-m", "later", "--no-gpg-sign")

	result := m.Remove(t.Context(), []Entry{entry}, RemoveOptions{DeleteBranch: true})
	got := result.Outcomes[0]
	if got.Status != StatusFailed || got.BranchDeleted {
		t.Fatalf("Remove() outcome = %+v, want failed with the branch kept", got)
	}
	if _, err := os.Stat(entry.Path); !os.IsNotExist(err) {
		t.Errorf("worktree directory still present: %v", err)
	}
	if !branchExists(t, dir, "feat-merged") {
		t.Error("branch feat-merged was deleted although it moved")
	}
}

func TestRemove_DeleteBranchDryRun(t *testing.T) {
	m, repo := setupRepo(t)
	dir, err := m.RepoDir(repo)
	if err != nil {
		t.Fatal(err)
	}
	entry := addEntry(t, m, repo, "feat-merged")

	result := m.Remove(t.Context(), []Entry{entry}, RemoveOptions{DeleteBranch: true, DryRun: true})
	if got := result.Outcomes[0]; got.Status != StatusPreview || got.BranchDeleted {
		t.Fatalf("Remove() outcome = %+v, want a preview", got)
	}
	if _, err := os.Stat(entry.Path); err != nil {
		t.Errorf("dry run removed the worktree: %v", err)
	}
	if !branchExists(t, dir, "feat-merged") {
		t.Error("dry run deleted branch feat-merged")
	}
}

func TestAdd_MissingBranchWithoutCreate(t *testing.T) {
	m, repo := setupRepo(t)

	result, err := m.Add(t.Context(), "feat-x", []config.Repository{repo}, AddOptions{})
	if err != nil {
		t.Fatalf("Add() error = %v", err)
	}
	outcome := result.Outcomes[0]
	if outcome.Status != StatusFailed {
		t.Fatalf("Add() outcome = %+v, want status %q", outcome, StatusFailed)
	}
	if _, err := os.Stat(m.WorktreesDir()); !os.IsNotExist(err) {
		t.Errorf("worktrees directory was created for a failed add: %v", err)
	}
}

func TestAdd_ExistingLocalBranch(t *testing.T) {
	m, repo := setupRepo(t)
	dir, err := m.RepoDir(repo)
	if err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "branch", "feat-x")

	result, err := m.Add(t.Context(), "feat-x", []config.Repository{repo}, AddOptions{})
	if err != nil {
		t.Fatalf("Add() error = %v", err)
	}
	if got := result.Outcomes[0]; got.Status != StatusCreated {
		t.Fatalf("Add() outcome = %+v, want status %q", got, StatusCreated)
	}
}

func TestAdd_DryRunAndDuplicate(t *testing.T) {
	m, repo := setupRepo(t)
	repos := []config.Repository{repo}

	result, err := m.Add(t.Context(), "feat-x", repos, AddOptions{Create: true, DryRun: true})
	if err != nil {
		t.Fatalf("Add(dry-run) error = %v", err)
	}
	if got := result.Outcomes[0]; got.Status != StatusPreview {
		t.Fatalf("Add(dry-run) outcome = %+v, want status %q", got, StatusPreview)
	}
	if _, err := os.Stat(m.PathFor(repo, "feat-x")); !os.IsNotExist(err) {
		t.Fatalf("dry run created a worktree: %v", err)
	}

	if _, err := m.Add(t.Context(), "feat-x", repos, AddOptions{Create: true}); err != nil {
		t.Fatalf("Add() error = %v", err)
	}
	again, err := m.Add(t.Context(), "feat-x", repos, AddOptions{Create: true})
	if err != nil {
		t.Fatalf("Add() second call error = %v", err)
	}
	if got := again.Outcomes[0]; got.Status != StatusSkipped {
		t.Errorf("Add() on existing worktree outcome = %+v, want status %q", got, StatusSkipped)
	}
}

func TestAdd_InvalidBranch(t *testing.T) {
	m, repo := setupRepo(t)

	if _, err := m.Add(t.Context(), "../escape", []config.Repository{repo}, AddOptions{Create: true}); err == nil {
		t.Error("Add(\"../escape\") error = nil, want error")
	}
}

func TestPrune(t *testing.T) {
	m, repo := setupRepo(t)
	repos := []config.Repository{repo}

	if _, err := m.Add(t.Context(), "feat-x", repos, AddOptions{Create: true}); err != nil {
		t.Fatalf("Add() error = %v", err)
	}
	// Delete the checkout behind git's back, leaving a stale admin entry.
	if err := os.RemoveAll(m.PathFor(repo, "feat-x")); err != nil {
		t.Fatal(err)
	}

	entries, err := m.List(t.Context(), repos, "")
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("len(List()) = %d, want 1 stale entry", len(entries))
	}

	// A dry run reports the stale entry without dropping it.
	preview := m.Prune(t.Context(), repos, true)
	if got := preview.Outcomes[0]; got.Status != StatusPreview {
		t.Fatalf("Prune(dry-run) outcome = %+v, want status %q", got, StatusPreview)
	}
	if entries, err := m.List(t.Context(), repos, ""); err != nil || len(entries) != 1 {
		t.Fatalf("dry run pruned the entry: entries = %v, err = %v", entries, err)
	}

	result := m.Prune(t.Context(), repos, false)
	if got := result.Outcomes[0]; got.Status != StatusPruned {
		t.Fatalf("Prune() outcome = %+v, want status %q", got, StatusPruned)
	}

	entries, err = m.List(t.Context(), repos, "")
	if err != nil {
		t.Fatalf("List() after prune error = %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("len(List()) after prune = %d, want 0", len(entries))
	}

	// Nothing left to prune must not be reported as a change.
	again := m.Prune(t.Context(), repos, false)
	if got := again.Outcomes[0]; got.Status != StatusSkipped {
		t.Errorf("Prune() with nothing stale outcome = %+v, want status %q", got, StatusSkipped)
	}
}

// The branch name is valid, so validateBranch lets it through and the
// containment check is what has to stop this before git creates anything.
func TestAdd_RepoPathEscapesWorktreesDir(t *testing.T) {
	m, _ := setupRepo(t)

	// repos/../escape is a real repository, so RepoDir resolves and the add
	// gets as far as the check; worktrees/../escape is outside the root.
	initGitRepo(t, filepath.Join(m.Root, "escape"))
	repo := config.Repository{Name: "escape", Path: "../escape", Type: config.RepoTypeClone}

	target := m.PathFor(repo, "feat-x")
	result, err := m.Add(t.Context(), "feat-x", []config.Repository{repo}, AddOptions{Create: true})
	if err != nil {
		t.Fatalf("Add() error = %v", err)
	}
	if got := result.Outcomes[0]; got.Status != StatusFailed {
		t.Fatalf("Add() outcome = %+v, want status %q", got, StatusFailed)
	}
	if _, err := os.Stat(target); err == nil {
		t.Errorf("worktree created outside the worktrees directory at %s", target)
	}
}

// Walking upwards must stop at the root, not continue into an empty sibling.
func TestRemoveEmptyDirs_StopsOutsideRoot(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "worktrees")
	outside := filepath.Join(base, "outside")
	for _, dir := range []string{root, outside} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}

	removeEmptyDirs(root, outside)

	if _, err := os.Stat(outside); err != nil {
		t.Errorf("removeEmptyDirs removed %s, which is outside the root: %v", outside, err)
	}
}

// A symlinked parent must not let a worktree land outside the root.
func TestAdd_SymlinkedParentEscapesWorktreesDir(t *testing.T) {
	m, repo := setupRepo(t)
	outside := t.TempDir()
	if err := os.MkdirAll(m.WorktreesDir(), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(m.WorktreesDir(), repo.Path)); err != nil {
		t.Fatal(err)
	}

	result, err := m.Add(t.Context(), "feat-x", []config.Repository{repo}, AddOptions{Create: true})
	if err != nil {
		t.Fatalf("Add() error = %v", err)
	}
	if got := result.Outcomes[0]; got.Status != StatusFailed {
		t.Fatalf("Add() outcome = %+v, want status %q", got, StatusFailed)
	}
	if _, err := os.Stat(filepath.Join(outside, "feat-x")); err == nil {
		t.Error("worktree created outside the worktrees directory")
	}
}

// setupClonedRepo clones a bare remote with one commit on main into
// <root>/repos/api, so the workspace repository has origin/main.
func setupClonedRepo(t *testing.T) (*Manager, config.Repository, string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not in PATH")
	}
	root := t.TempDir()
	seed := filepath.Join(root, "seed")
	initGitRepo(t, seed)
	runGit(t, seed, "branch", "-M", "main")
	remote := filepath.Join(root, "remote.git")
	runGit(t, root, "clone", "-q", "--bare", seed, remote)

	clone := filepath.Join(root, "repos", "api")
	runGit(t, root, "clone", "-q", remote, clone)
	runGit(t, clone, "config", "user.email", "xr@test")
	runGit(t, clone, "config", "user.name", "xr")
	runGit(t, clone, "config", "commit.gpgsign", "false")

	cfg := &config.Config{
		Workspace: "./repos",
		Worktrees: "./worktrees",
		Repositories: []config.Repository{
			{Name: "api", Path: "api", Type: config.RepoTypeClone, Branch: "main"},
		},
	}
	return New(root, cfg), cfg.Repositories[0], clone
}

func commitFile(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(name+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", name)
	runGit(t, dir, "commit", "-q", "-m", name)
}

func TestFinished_Merged(t *testing.T) {
	m, repo, clone := setupClonedRepo(t)
	repos := []config.Repository{repo}

	for _, branch := range []string{"feat-merged", "feat-x", "feat-wip", "feat-fresh"} {
		if _, err := m.Add(t.Context(), branch, repos, AddOptions{Create: true}); err != nil {
			t.Fatalf("Add(%s) error = %v", branch, err)
		}
	}
	commitFile(t, m.PathFor(repo, "feat-merged"), "merged.txt")
	commitFile(t, m.PathFor(repo, "feat-x"), "x.txt")
	commitFile(t, m.PathFor(repo, "feat-wip"), "wip.txt")

	// Squash-merge feat-merged and feat-x on the remote side, then fetch them.
	for _, branch := range []string{"feat-merged", "feat-x"} {
		runGit(t, clone, "merge", "-q", "--squash", branch)
		runGit(t, clone, "commit", "-q", "-m", branch)
	}
	runGit(t, clone, "push", "-q", "origin", "main")
	runGit(t, clone, "fetch", "-q", "origin")

	tests := []struct {
		pattern string
		want    []string
	}{
		{pattern: "", want: []string{"feat-merged", "feat-x"}},
		{pattern: "feat-x*", want: []string{"feat-x"}},
	}
	for _, tt := range tests {
		merged, skipped := finishWorktrees(t, m, repos, tt.pattern, FinishOptions{Merged: true})
		if len(skipped) != 0 {
			t.Errorf("Finished(%q) skipped = %+v, want none", tt.pattern, skipped)
		}
		if got := finishedBranches(merged); !slices.Equal(got, tt.want) {
			t.Errorf("Finished(%q) = %v, want %v", tt.pattern, got, tt.want)
		}
	}
}

// finishWorktrees judges the worktrees of repos whose branch matches pattern.
func finishWorktrees(t *testing.T, m *Manager, repos []config.Repository, pattern string, opts FinishOptions) ([]Finished, []Outcome) {
	t.Helper()
	entries, err := m.List(t.Context(), repos, pattern)
	if err != nil {
		t.Fatalf("List(%q) error = %v", pattern, err)
	}
	finished, skipped, err := m.Finished(t.Context(), entries, opts)
	if err != nil {
		t.Fatalf("Finished(%q, %+v) error = %v", pattern, opts, err)
	}
	return finished, skipped
}

func finishedBranches(finished []Finished) []string {
	branches := make([]string, 0, len(finished))
	for _, f := range finished {
		branches = append(branches, f.Entry.Branch)
	}
	slices.Sort(branches)
	return branches
}

func TestFinished_MergedNoOriginIsSkipped(t *testing.T) {
	m, repo := setupRepo(t)
	repos := []config.Repository{repo}
	if _, err := m.Add(t.Context(), "feat-x", repos, AddOptions{Create: true}); err != nil {
		t.Fatalf("Add() error = %v", err)
	}

	merged, skipped := finishWorktrees(t, m, repos, "", FinishOptions{Merged: true})
	if len(merged) != 0 {
		t.Errorf("merged = %+v, want none", merged)
	}
	if len(skipped) != 1 || skipped[0].Status != StatusSkipped || skipped[0].Repo != "api" {
		t.Errorf("skipped = %+v, want one skipped outcome for api", skipped)
	}

	// A repository with no worktree matching the pattern has nothing to skip.
	_, skipped = finishWorktrees(t, m, repos, "feat-merged*", FinishOptions{Merged: true})
	if len(skipped) != 0 {
		t.Errorf("skipped with a pattern matching nothing = %+v, want none", skipped)
	}
}

func TestAttachPullRequests(t *testing.T) {
	m, repo := setupRepo(t)
	repos := []config.Repository{repo}
	for _, b := range []string{"feat-pr", "feat-none", "feat-err"} {
		if _, err := m.Add(t.Context(), b, repos, AddOptions{Create: true}); err != nil {
			t.Fatalf("Add(%s) error = %v", b, err)
		}
	}

	m.FindPullRequest = func(_ context.Context, repoDir, branch string) (*github.PullRequest, error) {
		switch branch {
		case "feat-pr":
			return &github.PullRequest{Number: 4, State: github.StateOpen}, nil
		case "feat-err":
			return nil, github.ErrNotGitHub
		}
		return nil, nil
	}

	entries, err := m.List(t.Context(), repos, "")
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if err := m.AttachPullRequests(t.Context(), entries); err != nil {
		t.Fatalf("AttachPullRequests() error = %v", err)
	}

	byBranch := map[string]Entry{}
	for _, e := range entries {
		byBranch[e.Branch] = e
	}
	if e := byBranch["feat-pr"]; e.PR == nil || e.PR.Number != 4 || e.PRError != "" {
		t.Errorf("feat-pr = %+v, want PR #4", e)
	}
	if e := byBranch["feat-none"]; e.PR != nil || e.PRError != "" {
		t.Errorf("feat-none = %+v, want no PR and no error", e)
	}
	if e := byBranch["feat-err"]; e.PR != nil || e.PRError == "" {
		t.Errorf("feat-err = %+v, want PRError", e)
	}
}

// --jobs is a speed knob: entries keep the order of the repositories, and each
// pull request lands on its own branch, whichever worker finishes first.
func TestListAndAttach_JobsDoNotChangeResults(t *testing.T) {
	m, repo := setupRepo(t)
	repos := []config.Repository{repo}
	for _, name := range []string{"bravo", "charlie", "delta"} {
		dir := filepath.Join(m.reposDir(), name)
		runGit(t, m.reposDir(), "clone", "-q", filepath.Join(m.reposDir(), repo.Path), dir)
		repos = append(repos, config.Repository{Name: name, Path: name, Type: config.RepoTypeClone})
	}
	m.Config.Repositories = repos
	branches := []string{"feat-a", "feat-b", "feat-c"}
	for _, b := range branches {
		if _, err := m.Add(t.Context(), b, repos, AddOptions{Create: true}); err != nil {
			t.Fatalf("Add(%s) error = %v", b, err)
		}
	}
	var running, most atomic.Int32
	m.FindPullRequest = func(_ context.Context, repoDir, branch string) (*github.PullRequest, error) {
		now := running.Add(1)
		defer running.Add(-1)
		for old := most.Load(); now > old && !most.CompareAndSwap(old, now); old = most.Load() {
		}
		n := slices.Index(branches, branch)
		time.Sleep(time.Duration(len(branches)-n) * 2 * time.Millisecond) // later branches finish first
		if n == 1 {
			return nil, errors.New("lookup failed in " + filepath.Base(repoDir))
		}
		return &github.PullRequest{Number: n + 1, State: github.StateOpen}, nil
	}

	list := func(jobs int) []string {
		t.Helper()
		m.Jobs = jobs
		entries, err := m.List(t.Context(), repos, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := m.AttachPullRequests(t.Context(), entries); err != nil {
			t.Fatal(err)
		}
		var lines []string
		for _, e := range entries {
			number := 0
			if e.PR != nil {
				number = e.PR.Number
			}
			lines = append(lines, fmt.Sprintf("%s %s #%d %s", e.Repo, e.Branch, number, e.PRError))
		}
		return lines
	}
	want := list(1)
	if len(want) != len(repos)*len(branches) {
		t.Fatalf("sequential run listed %d entries, want %d: %v", len(want), len(repos)*len(branches), want)
	}
	if n := most.Load(); n != 1 {
		t.Errorf("jobs=1 ran %d lookups at once, want 1", n)
	}
	got := list(8)
	if n := most.Load(); n < 2 {
		t.Error("jobs=8 never ran two lookups at once")
	}
	if !slices.Equal(got, want) {
		t.Errorf("jobs=8:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestAttachPullRequests_Disabled(t *testing.T) {
	m, _ := setupRepo(t)
	t.Setenv(github.DisableEnv, "1")
	if err := m.AttachPullRequests(t.Context(), nil); !errors.Is(err, github.ErrDisabled) {
		t.Errorf("AttachPullRequests() with %s set = %v, want ErrDisabled", github.DisableEnv, err)
	}
}

// publishPullHead pushes, as refs/pull/<number>/head on origin, a commit made
// on top of branch's tip in another clone, as when review commits are pushed
// from elsewhere. The workspace repository never fetches it. It returns that
// commit.
func publishPullHead(t *testing.T, root, clone, branch string, number int) string {
	t.Helper()
	ref := fmt.Sprintf("refs/pull/%d/head", number)
	runGit(t, clone, "push", "-q", "origin", "refs/heads/"+branch+":"+ref)

	other := filepath.Join(root, fmt.Sprintf("other-%d", number))
	runGit(t, root, "clone", "-q", filepath.Join(root, "remote.git"), other)
	runGit(t, other, "config", "user.email", "xr@test")
	runGit(t, other, "config", "user.name", "xr")
	runGit(t, other, "config", "commit.gpgsign", "false")
	runGit(t, other, "fetch", "-q", "origin", ref)
	runGit(t, other, "checkout", "-q", "--detach", "FETCH_HEAD")
	commitFile(t, other, "review.txt")
	runGit(t, other, "push", "-q", "origin", "HEAD:"+ref)
	return gitOutput(t, other, "rev-parse", "HEAD")
}

func TestFinished_PullRequests(t *testing.T) {
	m, repo, clone := setupClonedRepo(t)
	repos := []config.Repository{repo}
	branches := []string{"feat-merged", "feat-x", "feat-wip", "feat-closed", "feat-closed-moved", "feat-pr", "feat-open", "feat-none", "feat-err"}
	for _, b := range branches {
		if _, err := m.Add(t.Context(), b, repos, AddOptions{Create: true}); err != nil {
			t.Fatalf("Add(%s) error = %v", b, err)
		}
		commitFile(t, m.PathFor(repo, b), b+".txt")
	}
	tip := func(b string) string { return gitOutput(t, m.PathFor(repo, b), "rev-parse", "HEAD") }

	// The pull request heads of feat-x and feat-closed are ahead of the local
	// tips and exist only on origin.
	xHead := publishPullHead(t, m.Root, clone, "feat-x", 2)
	closedHead := publishPullHead(t, m.Root, clone, "feat-closed", 4)
	// feat-wip and feat-closed-moved got a local commit after the pull request.
	wipHead, movedHead := tip("feat-wip"), tip("feat-closed-moved")
	commitFile(t, m.PathFor(repo, "feat-wip"), "more.txt")
	commitFile(t, m.PathFor(repo, "feat-closed-moved"), "more.txt")

	var lookedUp []string
	m.FindPullRequest = func(_ context.Context, _, branch string) (*github.PullRequest, error) {
		lookedUp = append(lookedUp, branch)
		switch branch {
		case "feat-merged":
			return &github.PullRequest{Number: 1, State: github.StateMerged, Head: tip(branch)}, nil
		case "feat-x":
			return &github.PullRequest{Number: 2, State: github.StateMerged, Head: xHead}, nil
		case "feat-wip":
			return &github.PullRequest{Number: 3, State: github.StateMerged, Head: wipHead}, nil
		case "feat-closed":
			return &github.PullRequest{Number: 4, State: github.StateClosed, Head: closedHead}, nil
		case "feat-closed-moved":
			return &github.PullRequest{Number: 5, State: github.StateClosed, Head: movedHead}, nil
		case "feat-pr":
			// No refs/pull/99/head on origin, so the head cannot be fetched.
			return &github.PullRequest{Number: 99, State: github.StateMerged, Head: strings.Repeat("f", 40)}, nil
		case "feat-open":
			return &github.PullRequest{Number: 6, State: github.StateOpen, Head: tip(branch)}, nil
		case "feat-err":
			return nil, github.ErrNotGitHub
		}
		return nil, nil
	}

	finished, skipped := finishWorktrees(t, m, repos, "", FinishOptions{PRMerged: true, Closed: true})
	if got := finishedBranches(finished); !slices.Equal(got, []string{"feat-closed", "feat-merged", "feat-x"}) {
		t.Errorf("Finished() = %v, want [feat-closed feat-merged feat-x]", got)
	}
	for _, f := range finished {
		want := "pr-merged"
		if f.Entry.Branch == "feat-closed" {
			want = "closed"
		}
		if f.Reason != want {
			t.Errorf("%s reason = %q, want %q", f.Entry.Branch, f.Reason, want)
		}
	}
	if got := skippedDetails(skipped); len(got) != 2 || !strings.Contains(got[0], "#99") || !strings.Contains(got[1], "lookup failed") {
		t.Errorf("skipped = %q, want the unfetchable head of #99 and the failed lookup", got)
	}
	if refs := gitOutput(t, clone, "for-each-ref", "refs/pull"); refs != "" {
		t.Errorf("fetching pull request heads created refs:\n%s", refs)
	}

	// Only the asked states count, and other heads are not fetched.
	finished, skipped = finishWorktrees(t, m, repos, "", FinishOptions{Closed: true})
	if got := finishedBranches(finished); !slices.Equal(got, []string{"feat-closed"}) {
		t.Errorf("Finished(closed) = %v, want [feat-closed]", got)
	}
	if got := skippedDetails(skipped); len(got) != 1 || !strings.Contains(got[0], "lookup failed") {
		t.Errorf("Finished(closed) skipped = %q, want only the failed lookup", got)
	}

	// A pattern leaves other branches out before gh is asked about them.
	lookedUp = nil
	finished, skipped = finishWorktrees(t, m, repos, "feat-x*", FinishOptions{PRMerged: true, Closed: true})
	if got := finishedBranches(finished); !slices.Equal(got, []string{"feat-x"}) {
		t.Errorf("Finished(feat-x*) = %v, want [feat-x]", got)
	}
	if len(skipped) != 0 {
		t.Errorf("Finished(feat-x*) skipped = %+v, want none", skipped)
	}
	if !slices.Equal(lookedUp, []string{"feat-x"}) {
		t.Errorf("Finished(feat-x*) looked up %v, want only feat-x", lookedUp)
	}
}

func skippedDetails(outcomes []Outcome) []string {
	details := make([]string, 0, len(outcomes))
	for _, o := range outcomes {
		if o.Status == StatusSkipped {
			details = append(details, o.Detail)
		}
	}
	slices.Sort(details)
	return details
}

func gitOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v in %s: %v", args, dir, err)
	}
	return strings.TrimSpace(string(out))
}

func TestAdd_CreateStartsFromOrigin(t *testing.T) {
	m, repo, clone := setupClonedRepo(t)
	repos := []config.Repository{repo}

	// origin/main moves ahead of the local main, as after a fetch.
	runGit(t, clone, "checkout", "-q", "-b", "tmp")
	commitFile(t, clone, "upstream.txt")
	runGit(t, clone, "update-ref", "refs/remotes/origin/main", "HEAD")
	runGit(t, clone, "checkout", "-q", "main")
	runGit(t, clone, "branch", "-q", "-D", "tmp")
	originMain := gitOutput(t, clone, "rev-parse", "origin/main")

	result, err := m.Add(t.Context(), "feat-x", repos, AddOptions{Create: true})
	if err != nil {
		t.Fatalf("Add() error = %v", err)
	}
	if got := result.Outcomes[0]; got.Status != StatusCreated || got.Detail != "create branch from origin/main" {
		t.Fatalf("Add() outcome = %+v, want created from origin/main", got)
	}
	if got := gitOutput(t, clone, "rev-parse", "feat-x"); got != originMain {
		t.Errorf("feat-x starts at %s, want origin/main %s", got, originMain)
	}
	if up := gitOutput(t, clone, "for-each-ref", "--format=%(upstream)", "refs/heads/feat-x"); up != "" {
		t.Errorf("feat-x upstream = %q, want none until pushed", up)
	}
}

func TestDefaultBase(t *testing.T) {
	_, _, clone := setupClonedRepo(t)
	runGit(t, clone, "branch", "-q", "local-only")

	tests := []struct {
		name   string
		branch string
		setup  func(t *testing.T)
		want   string
	}{
		{name: "configured branch on origin", branch: "main", want: "origin/main"},
		{name: "configured branch only local", branch: "local-only", want: "local-only"},
		{name: "no branch, origin/HEAD", setup: func(t *testing.T) { runGit(t, clone, "remote", "set-head", "origin", "main") }, want: "origin/main"},
		{name: "no branch, no origin/HEAD", setup: func(t *testing.T) { runGit(t, clone, "remote", "set-head", "origin", "--delete") }, want: "HEAD"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.setup != nil {
				tt.setup(t)
			}
			got, err := defaultBase(t.Context(), clone, config.Repository{Name: "api", Branch: tt.branch})
			if err != nil {
				t.Fatalf("defaultBase() error = %v", err)
			}
			if got != tt.want {
				t.Errorf("defaultBase() = %q, want %q", got, tt.want)
			}
		})
	}
}

// newBranch creates branch from main in the checkout at dir with one commit,
// and returns to main.
func newBranch(t *testing.T, dir, branch string) string {
	t.Helper()
	runGit(t, dir, "checkout", "-q", "-b", branch, "main")
	commitFile(t, dir, branch+".txt")
	runGit(t, dir, "checkout", "-q", "main")
	return gitOutput(t, dir, "rev-parse", "refs/heads/"+branch)
}

func TestBranches(t *testing.T) {
	m, _, clone := setupClonedRepo(t)
	// The configured branch differs from origin/HEAD, so each exclusion is
	// tested on its own.
	m.Config.Repositories[0].Branch = "local-only"
	repo := m.Config.Repositories[0]
	repos := []config.Repository{repo}
	runGit(t, clone, "remote", "set-head", "origin", "main")

	xHead := newBranch(t, clone, "feat-x")
	mergedHead := newBranch(t, clone, "feat-merged")
	newBranch(t, clone, "local-only")
	newBranch(t, clone, "feat-x-followup")
	if _, err := m.Add(t.Context(), "feat-x-followup", repos, AddOptions{}); err != nil {
		t.Fatalf("Add() error = %v", err)
	}
	// main is now checked out nowhere, so only origin/HEAD keeps it.
	newBranch(t, clone, "feat-wip")
	runGit(t, clone, "checkout", "-q", "feat-wip")

	tests := []struct {
		pattern string
		want    []Entry
	}{
		{pattern: "", want: []Entry{
			{Repo: "api", Branch: "feat-merged", Head: mergedHead},
			{Repo: "api", Branch: "feat-x", Head: xHead},
		}},
		{pattern: "feat-x*", want: []Entry{{Repo: "api", Branch: "feat-x", Head: xHead}}},
	}
	for _, tt := range tests {
		got, err := m.Branches(t.Context(), repos, tt.pattern)
		if err != nil {
			t.Fatalf("Branches(%q) error = %v", tt.pattern, err)
		}
		if !slices.EqualFunc(got, tt.want, func(a, b Entry) bool { return a == b }) {
			t.Errorf("Branches(%q) = %+v, want %+v", tt.pattern, got, tt.want)
		}
	}

	if _, err := m.Branches(t.Context(), repos, "["); err == nil {
		t.Error("Branches() with a malformed pattern: error = nil")
	}
}

// Branches reports each branch's upstream and how it compares with it.
func TestBranches_Upstream(t *testing.T) {
	m, repo, clone := setupClonedRepo(t)
	newBranch(t, clone, "pushed")
	newBranch(t, clone, "deleted")
	runGit(t, clone, "push", "-q", "-u", "origin", "pushed", "deleted")
	runGit(t, clone, "checkout", "-q", "pushed")
	commitFile(t, clone, "ahead.txt")
	runGit(t, clone, "checkout", "-q", "main")
	runGit(t, clone, "push", "-q", "origin", "--delete", "deleted")
	newBranch(t, clone, "unpushed")

	got, err := m.Branches(t.Context(), []config.Repository{repo}, "")
	if err != nil {
		t.Fatalf("Branches() error = %v", err)
	}
	type view struct {
		branch, status, upstream string
		gone                     bool
	}
	var views []view
	for _, e := range got {
		views = append(views, view{e.Branch, e.Status, e.Upstream, e.UpstreamGone})
	}
	want := []view{
		{"deleted", "", "origin/deleted", true},
		{"pushed", ">", "origin/pushed", false},
		{"unpushed", "", "", false},
	}
	if !slices.Equal(views, want) {
		t.Errorf("Branches() = %+v, want %+v", views, want)
	}
}

// Branches without a worktree are judged like worktrees.
func TestFinished_Branches(t *testing.T) {
	m, repo, clone := setupClonedRepo(t)
	repos := []config.Repository{repo}

	mergedTip := newBranch(t, clone, "feat-merged")
	newBranch(t, clone, "feat-x")
	closedTip := newBranch(t, clone, "feat-closed")
	wipPRHead := newBranch(t, clone, "feat-wip")
	runGit(t, clone, "checkout", "-q", "feat-wip")
	commitFile(t, clone, "more.txt")
	runGit(t, clone, "checkout", "-q", "main")
	xHead := publishPullHead(t, m.Root, clone, "feat-x", 2)

	runGit(t, clone, "merge", "-q", "--squash", "feat-merged")
	runGit(t, clone, "commit", "-q", "-m", "feat-merged")
	runGit(t, clone, "push", "-q", "origin", "main")
	runGit(t, clone, "fetch", "-q", "origin")

	m.FindPullRequest = func(_ context.Context, _, branch string) (*github.PullRequest, error) {
		switch branch {
		case "feat-merged":
			return &github.PullRequest{Number: 1, State: github.StateMerged, Head: mergedTip}, nil
		case "feat-x":
			return &github.PullRequest{Number: 2, State: github.StateMerged, Head: xHead}, nil
		case "feat-closed":
			return &github.PullRequest{Number: 3, State: github.StateClosed, Head: closedTip}, nil
		case "feat-wip":
			return &github.PullRequest{Number: 4, State: github.StateMerged, Head: wipPRHead}, nil
		}
		return nil, nil
	}

	entries, err := m.Branches(t.Context(), repos, "")
	if err != nil {
		t.Fatalf("Branches() error = %v", err)
	}
	finished, skipped, err := m.Finished(t.Context(), entries, FinishOptions{Merged: true, PRMerged: true, Closed: true})
	if err != nil {
		t.Fatalf("Finished() error = %v", err)
	}
	if len(skipped) != 0 {
		t.Errorf("Finished() skipped = %+v, want none", skipped)
	}
	// feat-merged is both merged and pr-merged: listed once, with the first
	// reason. feat-wip has a commit its pull request never had.
	var got []string
	for _, f := range finished {
		got = append(got, f.Entry.Branch+" "+f.Reason)
	}
	want := []string{"feat-merged merged", "feat-x pr-merged", "feat-closed closed"}
	if !slices.Equal(got, want) {
		t.Errorf("Finished() = %q, want %q", got, want)
	}
}

func TestDeleteBranches(t *testing.T) {
	m, repo := setupRepo(t)
	dir, err := m.RepoDir(repo)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range []string{"feat-merged", "feat-closed", "feat-wip"} {
		runGit(t, dir, "branch", b)
	}
	entries, err := m.Branches(t.Context(), []config.Repository{repo}, "feat-*")
	if err != nil || len(entries) != 3 {
		t.Fatalf("Branches() = %+v, %v; want three entries", entries, err)
	}
	// feat-wip moves after it was listed.
	runGit(t, dir, "checkout", "-q", "feat-wip")
	commitFile(t, dir, "later.txt")
	runGit(t, dir, "checkout", "-q", "-")

	preview := m.DeleteBranches(t.Context(), entries, true)
	for _, o := range preview.Outcomes {
		if o.Status != StatusPreview {
			t.Errorf("dry run outcome = %+v, want a preview", o)
		}
		if !branchExists(t, dir, o.Branch) {
			t.Errorf("dry run deleted branch %s", o.Branch)
		}
	}

	result := m.DeleteBranches(t.Context(), entries, false)
	status := map[string]string{}
	for _, o := range result.Outcomes {
		status[o.Branch] = o.Status
	}
	want := map[string]string{"feat-merged": StatusDeleted, "feat-closed": StatusDeleted, "feat-wip": StatusFailed}
	for b, s := range want {
		if status[b] != s {
			t.Errorf("%s status = %q, want %q", b, status[b], s)
		}
		if exists := branchExists(t, dir, b); exists != (s == StatusFailed) {
			t.Errorf("%s exists = %v after DeleteBranches", b, exists)
		}
	}
	if changed, _, failed := result.Counts(); changed != 2 || failed != 1 {
		t.Errorf("Counts() changed=%d failed=%d, want 2 and 1", changed, failed)
	}
}

func TestResultByRepo(t *testing.T) {
	r := &Result{Outcomes: []Outcome{
		{Repo: "api", Branch: "a", Status: StatusRemoved},
		{Repo: "web", Status: StatusSkipped, Detail: "nothing to prune"},
		{Repo: "api", Branch: "b", Status: StatusFailed, Detail: "dirty"},
		{Repo: "api", Status: StatusPruned},
		{Repo: "web", Branch: "c", Status: StatusPreview},
		{Repo: "lib", Branch: "d", Status: StatusRemoved},
		{Repo: "lib", Status: StatusPruned},
		{Repo: "lib", Branch: "e", Status: StatusFailed, Detail: "moved"},
		{Repo: "lib", Status: StatusFailed, Detail: "prune failed"},
	}}
	got := r.ByRepo()
	want := []RepoSummary{
		{Repo: "api", Status: StatusFailed, Error: "b: dirty", Counts: map[string]int{StatusRemoved: 1, StatusFailed: 1, StatusPruned: 1}},
		{Repo: "web", Status: StatusPreview, Counts: map[string]int{StatusSkipped: 1, StatusPreview: 1}},
		{Repo: "lib", Status: StatusFailed, Error: "e: moved; prune failed", Counts: map[string]int{StatusRemoved: 1, StatusPruned: 1, StatusFailed: 2}},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("ByRepo() =\n%v\nwant\n%v", got, want)
	}

	first := (&Result{Outcomes: []Outcome{{Repo: "api", Status: StatusRemoved}, {Repo: "api", Status: StatusPruned}}}).ByRepo()
	if first[0].Status != StatusRemoved {
		t.Errorf("ByRepo() status = %q, want the first change, %q", first[0].Status, StatusRemoved)
	}
}

func TestResultByRepoDuration(t *testing.T) {
	d := func(v time.Duration) *time.Duration { return &v }
	r := &Result{Outcomes: []Outcome{
		{Repo: "api", Branch: "a", Status: StatusRemoved, Duration: d(2 * time.Second)},
		{Repo: "api", Branch: "b", Status: StatusFailed, Duration: d(time.Second)},
		{Repo: "web", Status: StatusSkipped, Duration: d(time.Second)},
		{Repo: "lib", Branch: "c", Status: StatusPreview},
	}}
	got := map[string]*time.Duration{}
	for _, s := range r.ByRepo() {
		got[s.Repo] = s.Duration
	}
	if got["api"] == nil || *got["api"] != 3*time.Second {
		t.Errorf("api duration = %v, want the sum, 3s", got["api"])
	}
	if got["web"] == nil {
		t.Error("web has a timed skipped outcome but no duration")
	}
	if got["lib"] != nil {
		t.Errorf("lib has no recorded duration but reports %v", *got["lib"])
	}
}

func TestTimed(t *testing.T) {
	// timed does not branch on status: a skipped or preview outcome still took
	// the time to decide.
	if got := timed(t.Context(), "api", func(context.Context) Outcome { return Outcome{Status: StatusSkipped} }); got.Duration == nil {
		t.Error("timed() has no duration")
	}
}

func TestPerRepo(t *testing.T) {
	var entries []Entry
	for _, branch := range []string{"a", "b", "c", "d"} {
		for _, repo := range []string{"api", "web", "db"} {
			entries = append(entries, Entry{Repo: repo, Branch: branch})
		}
	}

	for _, jobs := range []int{1, 8} {
		t.Run(fmt.Sprintf("jobs=%d", jobs), func(t *testing.T) {
			var running, most atomic.Int32
			active := map[string]*atomic.Int32{"api": {}, "web": {}, "db": {}}
			var overlapped atomic.Bool
			got := perRepo(jobs, entries, func(e Entry) string {
				if active[e.Repo].Add(1) > 1 {
					overlapped.Store(true)
				}
				defer active[e.Repo].Add(-1)
				now := running.Add(1)
				defer running.Add(-1)
				for old := most.Load(); now > old && !most.CompareAndSwap(old, now); old = most.Load() {
				}
				time.Sleep(2 * time.Millisecond)
				return e.Repo + "/" + e.Branch
			})

			if overlapped.Load() {
				t.Error("two entries of one repository ran at once")
			}
			for i, e := range entries {
				if want := e.Repo + "/" + e.Branch; got[i] != want {
					t.Fatalf("result %d = %q, want %q (results out of entry order: %v)", i, got[i], want, got)
				}
			}
			if jobs == 1 && most.Load() != 1 {
				t.Errorf("jobs=1 ran %d entries at once, want 1", most.Load())
			}
			if jobs > 1 && most.Load() < 2 {
				t.Error("jobs=8 never ran two repositories at once")
			}
		})
	}
}

// addClonedRepo adds a repository cloned from its own bare remote, with one
// commit on main, to m's config. It returns the repository and its clone.
func addClonedRepo(t *testing.T, m *Manager, name string) (config.Repository, string) {
	t.Helper()
	seed := filepath.Join(m.Root, "seed-"+name)
	initGitRepo(t, seed)
	runGit(t, seed, "branch", "-M", "main")
	remote := filepath.Join(m.Root, name+".git")
	runGit(t, m.Root, "clone", "-q", "--bare", seed, remote)

	clone := filepath.Join(m.reposDir(), name)
	runGit(t, m.Root, "clone", "-q", remote, clone)
	runGit(t, clone, "config", "user.email", "xr@test")
	runGit(t, clone, "config", "user.name", "xr")
	runGit(t, clone, "config", "commit.gpgsign", "false")

	repo := config.Repository{Name: name, Path: name, Type: config.RepoTypeClone, Branch: "main"}
	m.Config.Repositories = append(m.Config.Repositories, repo)
	return repo, clone
}

// pushPullHead publishes branch as pull request number's head on the remote
// of clone, then adds a review commit to that head from another clone, so the
// head is not in clone until it is fetched. It returns the head.
func pushPullHead(t *testing.T, m *Manager, repo, clone, branch string, number int) string {
	t.Helper()
	ref := fmt.Sprintf("refs/pull/%d/head", number)
	runGit(t, clone, "push", "-q", "origin", "refs/heads/"+branch+":"+ref)
	other := filepath.Join(m.Root, fmt.Sprintf("review-%s-%d", repo, number))
	runGit(t, m.Root, "clone", "-q", filepath.Join(m.Root, repo+".git"), other)
	runGit(t, other, "config", "user.email", "xr@test")
	runGit(t, other, "config", "user.name", "xr")
	runGit(t, other, "fetch", "-q", "origin", ref)
	runGit(t, other, "checkout", "-q", "--detach", "FETCH_HEAD")
	commitFile(t, other, "review.txt")
	runGit(t, other, "push", "-q", "origin", "HEAD:"+ref)
	return gitOutput(t, other, "rev-parse", "HEAD")
}

// worktree prune and branch prune give the same verdicts, and the same
// outcomes in the same order, whatever Jobs is; with Jobs above 1 the
// removals and deletions in one repository still all succeed.
func TestPrune_JobsDoNotChangeResults(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not in PATH")
	}
	setup := func(t *testing.T) *Manager {
		t.Helper()
		m := New(t.TempDir(), &config.Config{Workspace: "./repos", Worktrees: "./worktrees"})
		heads := map[string]*github.PullRequest{}
		for i, name := range []string{"api", "web", "db"} {
			repo, clone := addClonedRepo(t, m, name)
			repos := []config.Repository{repo}
			// Worktrees: squash-merged, unmerged, pull request merged with a
			// head missing locally, pull request closed.
			for _, b := range []string{"wt-merged", "wt-wip", "wt-pr", "wt-closed"} {
				if _, err := m.Add(t.Context(), b, repos, AddOptions{Create: true}); err != nil {
					t.Fatalf("Add(%s/%s) error = %v", name, b, err)
				}
				commitFile(t, m.PathFor(repo, b), b+".txt")
			}
			// Branches without a worktree, judged the same ways.
			for _, b := range []string{"br-merged", "br-wip", "br-pr", "br-closed"} {
				newBranch(t, clone, b)
			}
			for _, b := range []string{"wt-merged", "br-merged"} {
				runGit(t, clone, "merge", "-q", "--squash", b)
				runGit(t, clone, "commit", "-q", "-m", b)
			}
			runGit(t, clone, "push", "-q", "origin", "main")
			runGit(t, clone, "fetch", "-q", "origin")
			for j, b := range []string{"wt-pr", "br-pr"} {
				number := 10*i + j + 1
				heads[name+" "+b] = &github.PullRequest{Number: number, State: github.StateMerged, Head: pushPullHead(t, m, name, clone, b, number)}
			}
			for _, b := range []string{"wt-closed", "br-closed"} {
				tip := gitOutput(t, clone, "rev-parse", "refs/heads/"+b)
				heads[name+" "+b] = &github.PullRequest{Number: 100 + i, State: github.StateClosed, Head: tip}
			}
		}
		m.FindPullRequest = func(_ context.Context, repoDir, branch string) (*github.PullRequest, error) {
			return heads[filepath.Base(repoDir)+" "+branch], nil
		}
		return m
	}
	opts := FinishOptions{Merged: true, PRMerged: true, Closed: true}
	outcomes := func(r *Result) []string {
		var lines []string
		for _, o := range r.Outcomes {
			lines = append(lines, fmt.Sprintf("%s %s %s %v %s", o.Repo, o.Branch, o.Status, o.BranchDeleted, o.Detail))
		}
		return lines
	}
	run := func(t *testing.T, jobs int) (verdicts, removed, deleted, pruned []string) {
		t.Helper()
		m := setup(t)
		m.Jobs = jobs

		entries, err := m.List(t.Context(), m.Config.Repositories, "")
		if err != nil {
			t.Fatal(err)
		}
		finished, skipped, err := m.Finished(t.Context(), entries, opts)
		if err != nil || len(skipped) != 0 {
			t.Fatalf("Finished(worktrees) skipped = %+v, err = %v", skipped, err)
		}
		var worktrees []Entry
		for _, f := range finished {
			verdicts = append(verdicts, f.Entry.Repo+" "+f.Entry.Branch+" "+f.Reason)
			worktrees = append(worktrees, f.Entry)
		}
		removed = outcomes(m.Remove(t.Context(), worktrees, RemoveOptions{DeleteBranch: true}))
		pruned = outcomes(m.Prune(t.Context(), m.Config.Repositories, false))

		branches, err := m.Branches(t.Context(), m.Config.Repositories, "br-*")
		if err != nil {
			t.Fatal(err)
		}
		finished, skipped, err = m.Finished(t.Context(), branches, opts)
		if err != nil || len(skipped) != 0 {
			t.Fatalf("Finished(branches) skipped = %+v, err = %v", skipped, err)
		}
		var done []Entry
		for _, f := range finished {
			verdicts = append(verdicts, f.Entry.Repo+" "+f.Entry.Branch+" "+f.Reason)
			done = append(done, f.Entry)
		}
		deleted = outcomes(m.DeleteBranches(t.Context(), done, false))
		return verdicts, removed, deleted, pruned
	}

	wantVerdicts, wantRemoved, wantDeleted, wantPruned := run(t, 1)
	// Three of each kind in each of three repositories.
	if len(wantVerdicts) != 18 {
		t.Fatalf("sequential run judged %d finished, want 18: %v", len(wantVerdicts), wantVerdicts)
	}
	for _, line := range slices.Concat(wantRemoved, wantDeleted) {
		if !strings.Contains(line, StatusRemoved+" true") && !strings.Contains(line, StatusDeleted+" false") {
			t.Errorf("sequential run outcome %q, want removed with its branch, or deleted", line)
		}
	}

	gotVerdicts, gotRemoved, gotDeleted, gotPruned := run(t, 8)
	for _, c := range []struct {
		name      string
		got, want []string
	}{
		{"verdicts", gotVerdicts, wantVerdicts},
		{"Remove", gotRemoved, wantRemoved},
		{"DeleteBranches", gotDeleted, wantDeleted},
		{"Prune", gotPruned, wantPruned},
	} {
		if !slices.Equal(c.got, c.want) {
			t.Errorf("jobs=8 %s:\n%s\nwant:\n%s", c.name, strings.Join(c.got, "\n"), strings.Join(c.want, "\n"))
		}
	}
}
