package git

import (
	"context"
	"fmt"
	"strings"
)

// Worktree describes a single entry of `git worktree list --porcelain`.
type Worktree struct {
	Path     string
	Head     string
	Branch   string // short branch name; empty when detached or bare
	Detached bool
	Bare     bool
	Locked   bool
	Prunable bool
	// Main reports whether this is the primary worktree of the repository
	// (the first entry git reports), as opposed to a linked worktree.
	Main bool
}

// Worktrees lists the worktrees registered for the repository at repoPath,
// including the main worktree.
func Worktrees(ctx context.Context, repoPath string) ([]Worktree, error) {
	out, err := RunOutput(ctx, repoPath, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	return parseWorktreePorcelain(string(out)), nil
}

// WorktreeAddOptions configures WorktreeAdd.
type WorktreeAddOptions struct {
	// CreateBranch creates the branch as part of adding the worktree
	// (git worktree add -b <branch> <dir> <Base>).
	CreateBranch bool
	// Base is the start point used when CreateBranch is set. Empty means HEAD.
	Base string
	// Track sets up the new branch to track Base as its upstream.
	Track bool
	// NoTrack keeps a remote-tracking Base from becoming the new branch's
	// upstream, which git would otherwise set up (branch.autoSetupMerge).
	NoTrack bool
}

// WorktreeAdd creates a worktree for branch at dir.
func WorktreeAdd(ctx context.Context, repoPath, dir, branch string, opts WorktreeAddOptions) error {
	args := []string{"worktree", "add"}
	if opts.CreateBranch {
		args = append(args, "-b", branch)
		if opts.Track {
			args = append(args, "--track")
		} else if opts.NoTrack {
			args = append(args, "--no-track")
		}
		args = append(args, dir)
		if opts.Base != "" {
			args = append(args, opts.Base)
		}
	} else {
		args = append(args, dir, branch)
	}
	return RunQuiet(ctx, repoPath, args...)
}

// WorktreeRemove removes the worktree at dir. force discards uncommitted changes.
func WorktreeRemove(ctx context.Context, repoPath, dir string, force bool) error {
	args := []string{"worktree", "remove"}
	if force {
		args = append(args, "--force")
	}
	args = append(args, dir)
	return RunQuiet(ctx, repoPath, args...)
}

// DeleteBranch deletes the local branch of the repository at repoPath, with
// its branch.<name>.* configuration, only while its tip is still expectedHead.
// A branch that moved holds commits the caller never looked at, so it is kept
// and an error says so. It uses -D because a branch merged by squash or rebase
// is not an ancestor of anything local, and -d would refuse it.
func DeleteBranch(ctx context.Context, repoPath, branch, expectedHead string) error {
	out, err := RunOutput(ctx, repoPath, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	if err != nil {
		return fmt.Errorf("resolving branch %s: %w", branch, err)
	}
	if head := strings.TrimSpace(string(out)); head != expectedHead {
		return fmt.Errorf("branch %s moved to %s since it was checked", branch, head)
	}
	return RunQuiet(ctx, repoPath, "branch", "-D", branch)
}

// Branch is a local branch and the commit it points to.
type Branch struct {
	Name string
	Head string
	// Upstream is the branch's upstream as a short name (origin/feat-x), empty
	// when it has none. UpstreamMark compares the branch with it as
	// Inspect's status does: "=", ">", "<" or "<>", or "gone" when the
	// upstream no longer exists (deleted on origin and pruned by a fetch).
	Upstream     string
	UpstreamMark string
}

// LocalBranches lists the local branches of the repository at repoPath.
func LocalBranches(ctx context.Context, repoPath string) ([]Branch, error) {
	// Full ref names, since refname:short turns ambiguous names into
	// heads/<name>; NUL cannot appear in a ref name.
	out, err := RunOutput(ctx, repoPath, "for-each-ref",
		"--format=%(objectname)%00%(refname)%00%(upstream:short)%00%(upstream:track,nobracket)", "refs/heads")
	if err != nil {
		return nil, fmt.Errorf("listing branches: %w", err)
	}
	var branches []Branch
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		fields := strings.Split(line, "\x00")
		if len(fields) != 4 {
			continue
		}
		b := Branch{Name: strings.TrimPrefix(fields[1], "refs/heads/"), Head: fields[0], Upstream: fields[2]}
		if b.Upstream != "" {
			b.UpstreamMark = trackMark(fields[3])
		}
		branches = append(branches, b)
	}
	return branches, nil
}

// trackMark turns %(upstream:track,nobracket) ("ahead 1, behind 2", "ahead 1",
// "behind 2", "gone", or empty when level) into an upstream mark.
func trackMark(track string) string {
	if track == "gone" {
		return "gone"
	}
	return upstreamMark(strings.Contains(track, "ahead"), strings.Contains(track, "behind"))
}

// upstreamMark is the status marker for a branch ahead of, behind, or level
// with its upstream.
func upstreamMark(ahead, behind bool) string {
	switch {
	case ahead && behind:
		return "<>"
	case ahead:
		return ">"
	case behind:
		return "<"
	default:
		return "="
	}
}

// WorktreePrune drops administrative entries for worktrees whose directory is
// gone, and returns git's verbose report of what was (or, with dryRun, would be)
// removed. An empty report means there was nothing to prune.
func WorktreePrune(ctx context.Context, repoPath string, dryRun bool) (string, error) {
	args := []string{"worktree", "prune", "--verbose"}
	if dryRun {
		args = append(args, "--dry-run")
	}
	out, err := RunCombinedOutput(ctx, repoPath, args...)
	report := strings.TrimSpace(string(out))
	if err != nil {
		if report != "" {
			return "", fmt.Errorf("%s", report)
		}
		return "", err
	}
	return report, nil
}

// RefExists reports whether ref resolves in the repository at repoPath.
func RefExists(ctx context.Context, repoPath, ref string) (bool, error) {
	err := RunOK(ctx, repoPath, []int{1}, "rev-parse", "--verify", "--quiet", ref)
	if err == nil {
		return true, nil
	}
	// rev-parse exits with 1 when the ref is missing.
	if exitedWith(err, 1) {
		return false, nil
	}
	return false, err
}

// parseWorktreePorcelain parses the output of `git worktree list --porcelain`.
// Records are separated by blank lines; the first record is the main worktree.
func parseWorktreePorcelain(out string) []Worktree {
	var (
		worktrees []Worktree
		current   *Worktree
	)

	flush := func() {
		if current != nil {
			worktrees = append(worktrees, *current)
			current = nil
		}
	}

	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			flush()
			continue
		}

		key, value, _ := strings.Cut(line, " ")
		switch key {
		case "worktree":
			flush()
			current = &Worktree{Path: value, Main: len(worktrees) == 0}
		case "HEAD":
			if current != nil {
				current.Head = value
			}
		case "branch":
			if current != nil {
				current.Branch = strings.TrimPrefix(value, "refs/heads/")
			}
		case "detached":
			if current != nil {
				current.Detached = true
			}
		case "bare":
			if current != nil {
				current.Bare = true
			}
		case "locked":
			if current != nil {
				current.Locked = true
			}
		case "prunable":
			if current != nil {
				current.Prunable = true
			}
		}
	}
	flush()

	return worktrees
}
