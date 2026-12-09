package worktree

import (
	"strings"
	"testing"
)

// Plain 'git worktree prune' is not branch-scoped, so -b alone must fail
// rather than look like it limited anything.
func TestPruneBranchNeedsMergedOrClosed(t *testing.T) {
	t.Chdir(t.TempDir()) // if the check regresses, no real repos.yaml is found
	pruneBranch = "feat-x*"
	t.Cleanup(func() { pruneBranch = "" })

	err := pruneCmd.RunE(pruneCmd, nil)
	if err == nil || !strings.Contains(err.Error(), "--merged or --closed") {
		t.Fatalf("prune -b without --merged or --closed: error = %v, want it to require one", err)
	}
}

// Plain 'git worktree prune' removes no worktree, so --delete-branch alone has
// no branch to delete and must fail rather than do nothing.
func TestPruneDeleteBranchNeedsMergedOrClosed(t *testing.T) {
	t.Chdir(t.TempDir()) // if the check regresses, no real repos.yaml is found
	pruneDeleteBranch = true
	t.Cleanup(func() { pruneDeleteBranch = false })

	err := pruneCmd.RunE(pruneCmd, nil)
	if err == nil || !strings.Contains(err.Error(), "--delete-branch") {
		t.Fatalf("prune --delete-branch without --merged or --closed: error = %v, want it to require one", err)
	}
}
