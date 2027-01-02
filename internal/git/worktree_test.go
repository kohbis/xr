package git

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestParseWorktreePorcelain(t *testing.T) {
	out := `worktree /ws/repos/api
HEAD 1111111111111111111111111111111111111111
branch refs/heads/main

worktree /ws/worktrees/api/feat-x
HEAD 2222222222222222222222222222222222222222
branch refs/heads/feat-x

worktree /ws/worktrees/api/feature/foo
HEAD 3333333333333333333333333333333333333333
detached
locked

worktree /ws/worktrees/api/stale
HEAD 4444444444444444444444444444444444444444
branch refs/heads/stale
prunable gitdir file points to non-existent location
`

	got := parseWorktreePorcelain(out)
	if len(got) != 4 {
		t.Fatalf("len = %d, want 4", len(got))
	}

	want := []Worktree{
		{Path: "/ws/repos/api", Head: "1111111111111111111111111111111111111111", Branch: "main", Main: true},
		{Path: "/ws/worktrees/api/feat-x", Head: "2222222222222222222222222222222222222222", Branch: "feat-x"},
		{Path: "/ws/worktrees/api/feature/foo", Head: "3333333333333333333333333333333333333333", Detached: true, Locked: true},
		{Path: "/ws/worktrees/api/stale", Head: "4444444444444444444444444444444444444444", Branch: "stale", Prunable: true},
	}

	for i, w := range want {
		if got[i] != w {
			t.Errorf("worktree[%d] = %+v, want %+v", i, got[i], w)
		}
	}
}

func TestParseWorktreePorcelain_BareAndNoTrailingBlankLine(t *testing.T) {
	out := `worktree /ws/repos/api.git
bare`

	got := parseWorktreePorcelain(out)
	if len(got) != 1 {
		t.Fatalf("len = %d, want 1", len(got))
	}
	if !got[0].Bare || !got[0].Main {
		t.Errorf("got %+v, want bare main worktree", got[0])
	}
}

func TestParseWorktreePorcelain_Empty(t *testing.T) {
	if got := parseWorktreePorcelain(""); len(got) != 0 {
		t.Errorf("len = %d, want 0", len(got))
	}
}

func TestDeleteBranch(t *testing.T) {
	dir := setupMergeRepo(t)
	commitOn(t, dir, "feat-merged", true, "a.txt")
	runGit(t, dir, "config", "branch.feat-merged.remote", "origin")
	runGit(t, dir, "checkout", "-q", "main")
	head := strings.TrimSpace(runGit(t, dir, "rev-parse", "refs/heads/feat-merged"))

	// feat-merged is not an ancestor of main, as after a squash merge.
	if err := DeleteBranch(t.Context(), dir, "feat-merged", head); err != nil {
		t.Fatalf("DeleteBranch() = %v, want nil", err)
	}
	if ok, err := RefExists(t.Context(), dir, "refs/heads/feat-merged"); err != nil || ok {
		t.Errorf("branch still exists after DeleteBranch (exists=%v, err=%v)", ok, err)
	}
	if out := runGit(t, dir, "config", "--list"); strings.Contains(out, "branch.feat-merged.") {
		t.Errorf("branch config left behind:\n%s", out)
	}
}

func TestDeleteBranch_MovedIsKept(t *testing.T) {
	dir := setupMergeRepo(t)
	commitOn(t, dir, "feat-merged", true, "a.txt")
	head := strings.TrimSpace(runGit(t, dir, "rev-parse", "refs/heads/feat-merged"))
	commitOn(t, dir, "feat-merged", false, "later.txt")
	runGit(t, dir, "checkout", "-q", "main")

	if err := DeleteBranch(t.Context(), dir, "feat-merged", head); err == nil {
		t.Fatal("DeleteBranch() on a branch that moved = nil, want error")
	}
	if ok, err := RefExists(t.Context(), dir, "refs/heads/feat-merged"); err != nil || !ok {
		t.Errorf("branch that moved was deleted (exists=%v, err=%v)", ok, err)
	}
}

func TestLocalBranches(t *testing.T) {
	dir := setupMergeRepo(t)
	commitOn(t, dir, "feat/x", true, "a.txt")
	runGit(t, dir, "checkout", "-q", "main")
	// A tag with a branch's name makes the short ref name ambiguous.
	runGit(t, dir, "tag", "feat/x", "main")

	got, err := LocalBranches(t.Context(), dir)
	if err != nil {
		t.Fatalf("LocalBranches() error = %v", err)
	}
	want := []Branch{
		{Name: "feat/x", Head: strings.TrimSpace(runGit(t, dir, "rev-parse", "refs/heads/feat/x"))},
		{Name: "main", Head: strings.TrimSpace(runGit(t, dir, "rev-parse", "refs/heads/main"))},
	}
	if !slices.Equal(got, want) {
		t.Errorf("LocalBranches() = %+v, want %+v", got, want)
	}
}

// Each local branch reports its upstream and how it compares with it.
func TestLocalBranches_Upstream(t *testing.T) {
	origin := setupMergeRepo(t)
	for _, b := range []string{"level", "ahead", "behind", "both", "gone"} {
		runGit(t, origin, "branch", b, "main")
	}
	dir := filepath.Join(t.TempDir(), "clone")
	runGit(t, filepath.Dir(dir), "clone", "-q", origin, dir)
	configGitIdentity(t, dir)
	runGit(t, dir, "config", "commit.gpgsign", "false")
	for _, b := range []string{"level", "ahead", "behind", "both", "gone"} {
		runGit(t, dir, "branch", "--track", b, "origin/"+b)
	}
	runGit(t, dir, "branch", "local", "main")

	commitOn(t, dir, "ahead", false, "a.txt")
	commitOn(t, dir, "both", false, "b.txt")
	commitOn(t, origin, "behind", false, "c.txt")
	commitOn(t, origin, "both", false, "d.txt")
	runGit(t, origin, "checkout", "-q", "main")
	runGit(t, origin, "branch", "-D", "gone")
	runGit(t, dir, "checkout", "-q", "main")
	runGit(t, dir, "fetch", "-q", "--prune", "origin")

	got, err := LocalBranches(t.Context(), dir)
	if err != nil {
		t.Fatalf("LocalBranches() error = %v", err)
	}
	want := map[string][2]string{
		"level":  {"origin/level", "="},
		"ahead":  {"origin/ahead", ">"},
		"behind": {"origin/behind", "<"},
		"both":   {"origin/both", "<>"},
		"gone":   {"origin/gone", "gone"},
		"local":  {"", ""},
		"main":   {"origin/main", "="},
	}
	if len(got) != len(want) {
		t.Fatalf("LocalBranches() = %+v, want %d branches", got, len(want))
	}
	for _, b := range got {
		w, ok := want[b.Name]
		if !ok {
			t.Errorf("unexpected branch %q", b.Name)
			continue
		}
		if b.Upstream != w[0] || b.UpstreamMark != w[1] {
			t.Errorf("%s: upstream %q mark %q, want %q %q", b.Name, b.Upstream, b.UpstreamMark, w[0], w[1])
		}
	}
}
