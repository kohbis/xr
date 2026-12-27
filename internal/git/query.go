package git

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
)

func CurrentBranch(ctx context.Context, repoPath string) (string, error) {
	if _, err := os.Stat(repoPath); err != nil {
		return "", err
	}
	isWorktree, err := isGitWorktree(ctx, repoPath)
	if err != nil {
		return "", err
	}
	if !isWorktree {
		return "", fmt.Errorf("not a git worktree")
	}
	return gitCurrentBranch(ctx, repoPath)
}

func RemoteURL(ctx context.Context, repoPath string) (string, error) {
	out, err := RunOutputOK(ctx, repoPath, []int{2}, "remote", "get-url", "origin") // 2: no such remote
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func ShortCommit(ctx context.Context, repoPath string) (string, error) {
	out, err := RunOutput(ctx, repoPath, "rev-parse", "--short", "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func CheckIgnore(ctx context.Context, repoPath string, path string) (bool, error) {
	err := RunOK(ctx, repoPath, []int{1}, "check-ignore", "-q", "--", path)
	if err == nil {
		return true, nil
	}
	if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() == 1 {
		return false, nil
	}
	return false, err
}

// ListFiles returns the paths, relative to repoPath, of the files git knows
// about in the repository: tracked files plus untracked files that are not
// ignored. It is the file set a user would expect a cross-repository scan to
// cover, since ignored build output and vendored trees are excluded.
func ListFiles(ctx context.Context, repoPath string) ([]string, error) {
	out, err := RunOutput(ctx, repoPath, "ls-files", "--cached", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	var files []string
	for _, p := range strings.Split(string(out), "\x00") {
		if p != "" {
			files = append(files, p)
		}
	}
	// A file in a merge conflict is listed once for each side.
	return slices.Compact(files), nil
}
