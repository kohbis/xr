package git

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
)

func gitHasStash(ctx context.Context, repoPath string) (bool, error) {
	return RefExists(ctx, repoPath, "refs/stash")
}

func gitHasHead(ctx context.Context, repoPath string) (bool, error) {
	return RefExists(ctx, repoPath, "HEAD")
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

func gitUpstreamMark(ctx context.Context, repoPath string) (string, error) {
	if err := RunOK(ctx, repoPath, []int{128}, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{u}"); err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() == 128 {
			return "", nil
		}
		return "", err
	}

	out, err := RunOutput(ctx, repoPath, "rev-list", "--left-right", "--count", "HEAD...@{upstream}")
	if err != nil {
		return "", err
	}
	fields := strings.Fields(strings.TrimSpace(string(out)))
	if len(fields) != 2 {
		return "", fmt.Errorf("unexpected rev-list output: %q", strings.TrimSpace(string(out)))
	}
	ahead := fields[0] != "0"
	behind := fields[1] != "0"
	switch {
	case ahead && behind:
		return "<>", nil
	case ahead:
		return ">", nil
	case behind:
		return "<", nil
	default:
		return "=", nil
	}
}

func isGitWorktree(ctx context.Context, repoPath string) (bool, error) {
	out, err := RunOutput(ctx, repoPath, "rev-parse", "--is-inside-work-tree")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(string(out)) == "true", nil
}
