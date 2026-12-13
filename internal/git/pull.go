package git

import (
	"context"
	"fmt"
	"os/exec"
)

// ContainedInPullHead reports whether commit is contained in head, the commit
// pull request number pointed at on GitHub: the two are equal, or commit is an
// ancestor of head. A head that is not in the repository is fetched from
// origin's refs/pull/<number>/head first, which still works after the pull
// request's branch was deleted. The fetch writes no ref and no FETCH_HEAD.
func ContainedInPullHead(ctx context.Context, repoPath, commit string, number int, head string) (bool, error) {
	if commit == head {
		return true, nil
	}
	present, err := commitExists(ctx, repoPath, head)
	if err != nil {
		return false, err
	}
	if !present {
		if err := fetchPullHead(ctx, repoPath, number); err != nil {
			return false, err
		}
	}
	return isAncestor(ctx, repoPath, commit, head)
}

// commitExists reports whether sha names a commit in the repository.
func commitExists(ctx context.Context, repoPath, sha string) (bool, error) {
	err := RunOK(ctx, repoPath, []int{1, 128}, "cat-file", "-e", sha+"^{commit}")
	if err == nil {
		return true, nil
	}
	if _, ok := err.(*exec.ExitError); ok {
		return false, nil
	}
	return false, fmt.Errorf("cat-file %s: %w", sha, err)
}

// fetchPullHead fetches the objects of pull request number's head from origin
// without creating a local ref.
func fetchPullHead(ctx context.Context, repoPath string, number int) error {
	ref := fmt.Sprintf("refs/pull/%d/head", number)
	if err := RunQuiet(ctx, repoPath, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "origin", ref); err != nil {
		return fmt.Errorf("fetching %s from origin: %w", ref, err)
	}
	return nil
}
