package git

import (
	"context"
	"strings"
)

func gitHasStash(ctx context.Context, repoPath string) (bool, error) {
	return RefExists(ctx, repoPath, "refs/stash")
}

func gitCurrentBranch(ctx context.Context, repoPath string) (string, error) {
	out, err := RunOutput(ctx, repoPath, "branch", "--show-current")
	if err != nil {
		return "", err
	}
	branch := strings.TrimSpace(string(out))
	if branch == "" {
		return "(detached)", nil
	}
	return branch, nil
}

func isGitWorktree(ctx context.Context, repoPath string) (bool, error) {
	out, err := RunOutput(ctx, repoPath, "rev-parse", "--is-inside-work-tree")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(string(out)) == "true", nil
}
