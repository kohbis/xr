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

	pruneCmd.SetContext(t.Context())

	err := pruneCmd.RunE(pruneCmd, nil)
	if err == nil || !strings.Contains(err.Error(), "--merged, --pr-merged or --closed") {
		t.Fatalf("prune -b without --merged or --closed: error = %v, want it to require one", err)
	}
}

// Plain 'git worktree prune' removes no worktree, so --delete-branch alone has
// no branch to delete and must fail rather than do nothing.
func TestPruneDeleteBranchNeedsMergedOrClosed(t *testing.T) {
	t.Chdir(t.TempDir()) // if the check regresses, no real repos.yaml is found
	pruneDeleteBranch = true
	t.Cleanup(func() { pruneDeleteBranch = false })

	pruneCmd.SetContext(t.Context())

	err := pruneCmd.RunE(pruneCmd, nil)
	if err == nil || !strings.Contains(err.Error(), "--delete-branch") {
		t.Fatalf("prune --delete-branch without --merged or --closed: error = %v, want it to require one", err)
	}
}

// --pr-merged removes worktrees too, so it satisfies what -b and
// --delete-branch need.
func TestPrunePRMergedSatisfiesBranchAndDeleteBranch(t *testing.T) {
	t.Chdir(t.TempDir()) // no repos.yaml, so the run stops at loading the config
	pruneBranch, pruneDeleteBranch, prunePRMerged = "feat-x*", true, true
	t.Cleanup(func() { pruneBranch, pruneDeleteBranch, prunePRMerged = "", false, false })

	pruneCmd.SetContext(t.Context())

	err := pruneCmd.RunE(pruneCmd, nil)
	if err == nil {
		t.Fatal("prune --pr-merged without repos.yaml: error = nil, want a config error")
	}
	if strings.Contains(err.Error(), "needs") {
		t.Errorf("prune --pr-merged -b --delete-branch: error = %v, want the flag check to pass", err)
	}
}
