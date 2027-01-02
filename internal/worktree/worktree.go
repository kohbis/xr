// Package worktree manages git worktrees for the repositories of a workspace.
//
// A worktree is identified by the pair (repository, branch): git itself refuses
// to check out the same branch in two worktrees, so that pair is the smallest
// unit that can exist. Nothing about worktrees is persisted in repos.yaml —
// `git worktree list` is the single source of truth, which keeps xr in step
// with worktrees created or deleted outside of it.
//
// Worktrees are placed at <worktrees dir>/<repo path>/<branch>. Branch names
// containing slashes nest as directories, mirroring git's own ref namespace.
package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kohbis/xr/internal/config"
	"github.com/kohbis/xr/internal/git"
	"github.com/kohbis/xr/internal/github"
	"github.com/kohbis/xr/internal/parallel"
	"github.com/kohbis/xr/internal/pathsafe"
	"github.com/kohbis/xr/internal/telemetry"
)

// Manager performs worktree operations across the repositories of a workspace.
type Manager struct {
	Config *config.Config
	// Root is the directory containing repos.yaml; workspace and worktree
	// directories are resolved relative to it.
	Root string
	// FindPullRequest looks up the pull request of a branch in the git
	// repository at repoDir. Nil means github.LatestPullRequestFor; tests set it
	// to avoid running gh.
	FindPullRequest func(ctx context.Context, repoDir, branch string) (*github.PullRequest, error)
	// Jobs is how many repositories, or entries, are worked on at once: List,
	// Branches and Prune read that many repositories, AttachPullRequests looks
	// up that many pull requests, and Finished checks that many entries. Remove
	// and DeleteBranches work on that many repositories, one entry at a time
	// within each (see perRepo). Values below 2 do one at a time, and results
	// are in the same order either way.
	Jobs int
}

func New(root string, cfg *config.Config) *Manager {
	return &Manager{Root: root, Config: cfg}
}

// WorktreesDir returns the directory holding all worktrees of the workspace.
func (m *Manager) WorktreesDir() string {
	return filepath.Join(m.Root, m.Config.Worktrees)
}

func (m *Manager) reposDir() string {
	return filepath.Join(m.Root, m.Config.Workspace)
}

// RepoDir returns the git directory backing repo, resolving symlink repos to
// their real location.
func (m *Manager) RepoDir(repo config.Repository) (string, error) {
	path := filepath.Join(m.reposDir(), repo.Path)
	if _, err := os.Lstat(path); err != nil {
		return "", fmt.Errorf("missing in workspace (run 'xr repo sync --clone-missing'): %s", path)
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("resolving %s: %w", path, err)
	}
	if _, err := os.Stat(filepath.Join(resolved, ".git")); err != nil {
		return "", fmt.Errorf("not a git repository: %s", resolved)
	}
	return resolved, nil
}

// repoDirs maps repository name to backing git directory, leaving out the ones
// not usable in the workspace. Callers treat an absent name as "not available",
// so the reason RepoDir gave is dropped.
func (m *Manager) repoDirs(repos []config.Repository) map[string]string {
	dirs := make(map[string]string, len(repos))
	for _, repo := range repos {
		dir, err := m.RepoDir(repo)
		if err != nil {
			continue
		}
		dirs[repo.Name] = dir
	}
	return dirs
}

// PathFor returns the worktree directory for repo and branch.
func (m *Manager) PathFor(repo config.Repository, branch string) string {
	return filepath.Join(m.WorktreesDir(), repo.Path, filepath.FromSlash(branch))
}

// SelectRepos applies --repo and --tag: a repository must match both, like the
// other commands that take -t. An empty names or tags slice does not filter.
// Names are checked against the whole config, so a misspelled --repo is an
// error even when --tag would have excluded it.
func (m *Manager) SelectRepos(names, tags []string) ([]config.Repository, error) {
	repos, err := m.reposNamed(names)
	if err != nil || len(tags) == 0 {
		return repos, err
	}
	tagged := make(map[string]bool)
	for _, r := range m.Config.WithTags(tags).Repositories {
		tagged[r.Name] = true
	}
	return slices.DeleteFunc(repos, func(r config.Repository) bool { return !tagged[r.Name] }), nil
}

// reposNamed resolves repository names against the config. An empty names
// slice selects every repository.
func (m *Manager) reposNamed(names []string) ([]config.Repository, error) {
	if len(names) == 0 {
		return slices.Clone(m.Config.Repositories), nil
	}
	byName := make(map[string]config.Repository, len(m.Config.Repositories))
	for _, r := range m.Config.Repositories {
		byName[r.Name] = r
	}
	repos := make([]config.Repository, 0, len(names))
	seen := make(map[string]struct{}, len(names))
	for _, name := range names {
		r, ok := byName[name]
		if !ok {
			return nil, fmt.Errorf("repository %q not found in config", name)
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		repos = append(repos, r)
	}
	return repos, nil
}

// Entry is a linked worktree of one repository.
type Entry struct {
	Repo     string `json:"repo"`
	Branch   string `json:"branch,omitempty"`
	Path     string `json:"path,omitempty"`
	Head     string `json:"head,omitempty"`
	Detached bool   `json:"detached,omitempty"`
	Locked   bool   `json:"locked,omitempty"`
	Prunable bool   `json:"prunable,omitempty"`
	Status   string `json:"status,omitempty"`
	// Upstream is the upstream of a branch listed by Branches (origin/feat-x),
	// empty when it has none or for a worktree entry. UpstreamGone is true when
	// that upstream no longer exists.
	Upstream     string `json:"upstream,omitempty"`
	UpstreamGone bool   `json:"upstream_gone,omitempty"`
	// PR is the latest pull request of Branch, filled by AttachPullRequests;
	// nil when there is none or the lookup failed (see PRError).
	PR      *github.PullRequest `json:"pr,omitempty"`
	PRError string              `json:"pr_error,omitempty"`
}

// List returns the linked worktrees of the given repositories. The main
// worktree of each repository is excluded — that is the checkout managed by
// `xr repo sync`. When branchPattern is non-empty it filters branches by glob.
func (m *Manager) List(ctx context.Context, repos []config.Repository, branchPattern string) ([]Entry, error) {
	if err := validatePattern(branchPattern); err != nil {
		return nil, err
	}

	type listed struct {
		entries []Entry
		err     error
	}
	results := parallel.Results(len(repos), m.Jobs, func(i int) listed {
		entries, err := m.listRepo(ctx, repos[i], branchPattern)
		return listed{entries, err}
	})

	var entries []Entry
	for _, r := range results {
		if r.err != nil {
			return nil, r.err
		}
		entries = append(entries, r.entries...)
	}
	return entries, nil
}

// listRepo is List for one repository; one that is not available in the
// workspace has no entries.
func (m *Manager) listRepo(ctx context.Context, repo config.Repository, branchPattern string) ([]Entry, error) {
	dir, err := m.RepoDir(repo)
	if err != nil {
		return nil, nil
	}
	worktrees, err := git.Worktrees(ctx, dir)
	if err != nil {
		return nil, fmt.Errorf("listing worktrees of %s: %w", repo.Name, err)
	}
	var entries []Entry
	for _, wt := range worktrees {
		if wt.Main || wt.Bare {
			continue
		}
		ok, err := matchBranch(branchPattern, wt.Branch)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		entries = append(entries, Entry{
			Repo:     repo.Name,
			Branch:   wt.Branch,
			Path:     wt.Path,
			Head:     wt.Head,
			Detached: wt.Detached,
			Locked:   wt.Locked,
			Prunable: wt.Prunable,
			Status:   worktreeStatus(ctx, wt),
		})
	}
	return entries, nil
}

// Branches returns the local branches of the given repositories that no
// worktree has checked out, as entries with an empty Path. A branch checked out
// in any worktree (the main checkout included), the branch configured in
// repos.yaml, and the branch origin/HEAD points to are left out, so what
// remains is safe to delete once judged finished. When branchPattern is
// non-empty it filters branches by glob, as in List.
func (m *Manager) Branches(ctx context.Context, repos []config.Repository, branchPattern string) ([]Entry, error) {
	if err := validatePattern(branchPattern); err != nil {
		return nil, err
	}

	type listed struct {
		entries []Entry
		err     error
	}
	results := parallel.Results(len(repos), m.Jobs, func(i int) listed {
		entries, err := m.repoBranches(ctx, repos[i], branchPattern)
		return listed{entries, err}
	})

	var entries []Entry
	for _, r := range results {
		if r.err != nil {
			return nil, r.err
		}
		entries = append(entries, r.entries...)
	}
	return entries, nil
}

// repoBranches is Branches for one repository; one that is not available in
// the workspace has none.
func (m *Manager) repoBranches(ctx context.Context, repo config.Repository, branchPattern string) ([]Entry, error) {
	dir, err := m.RepoDir(repo)
	if err != nil {
		return nil, nil
	}
	keep, err := keptBranches(ctx, dir, repo)
	if err != nil {
		return nil, fmt.Errorf("listing branches of %s: %w", repo.Name, err)
	}
	branches, err := git.LocalBranches(ctx, dir)
	if err != nil {
		return nil, fmt.Errorf("listing branches of %s: %w", repo.Name, err)
	}
	var entries []Entry
	for _, b := range branches {
		if keep[b.Name] {
			continue
		}
		ok, err := matchBranch(branchPattern, b.Name)
		if err != nil {
			return nil, err
		}
		if ok {
			e := Entry{Repo: repo.Name, Branch: b.Name, Head: b.Head, Upstream: b.Upstream}
			if b.UpstreamMark == "gone" {
				e.UpstreamGone = true
			} else {
				e.Status = b.UpstreamMark
			}
			entries = append(entries, e)
		}
	}
	return entries, nil
}

// perRepo calls fn for each of entries and returns the results in the order of
// entries. The entries of one repository run one after another, and different
// repositories run concurrently, up to jobs at once. It is for work that
// writes to the repository (deleting a branch, removing a worktree, fetching):
// two such git commands in one repository at the same time can fail on its
// locks, which work in different repositories never shares.
func perRepo[T any](jobs int, entries []Entry, fn func(e Entry) T) []T {
	var groups [][]int
	groupOf := map[string]int{}
	for i, e := range entries {
		g, ok := groupOf[e.Repo]
		if !ok {
			g = len(groups)
			groupOf[e.Repo] = g
			groups = append(groups, nil)
		}
		groups[g] = append(groups[g], i)
	}

	results := make([]T, len(entries))
	// Each group writes only to the indexes of its own entries.
	parallel.Results(len(groups), jobs, func(g int) struct{} {
		for _, i := range groups[g] {
			results[i] = fn(entries[i])
		}
		return struct{}{}
	})
	return results
}

// keptBranches returns the branches of the repository at dir that Branches
// never offers: those checked out in a worktree, the configured branch, and
// the branch origin/HEAD points to.
func keptBranches(ctx context.Context, dir string, repo config.Repository) (map[string]bool, error) {
	worktrees, err := git.Worktrees(ctx, dir)
	if err != nil {
		return nil, err
	}
	keep := map[string]bool{}
	for _, wt := range worktrees {
		if wt.Branch != "" {
			keep[wt.Branch] = true
		}
	}
	if repo.Branch != "" {
		keep[repo.Branch] = true
	}
	originHead, err := git.RemoteDefaultRef(ctx, dir, "")
	if err != nil {
		return nil, fmt.Errorf("resolving origin/HEAD: %w", err)
	}
	if originHead != "" {
		keep[strings.TrimPrefix(originHead, "refs/remotes/origin/")] = true
	}
	return keep, nil
}

func worktreeStatus(ctx context.Context, wt git.Worktree) string {
	if wt.Prunable {
		return "!"
	}
	snapshot, err := git.Inspect(ctx, wt.Path)
	if err != nil {
		return "!"
	}
	return snapshot.Status
}

// AttachPullRequests fills PR on each entry with the latest pull request of its
// branch on GitHub. It fails as a whole only when gh cannot be used at all; a
// repository whose lookup fails (origin not on GitHub, gh not logged in) gets
// PRError on its entries instead. Detached worktrees are left alone.
func (m *Manager) AttachPullRequests(ctx context.Context, entries []Entry) error {
	find := m.FindPullRequest
	if find == nil {
		if err := github.Available(); err != nil {
			return err
		}
		find = github.LatestPullRequestFor
	}

	dirByRepo := m.repoDirs(m.Config.Repositories)
	attached := parallel.Results(len(entries), m.Jobs, func(i int) Entry {
		e := entries[i]
		if e.Branch == "" {
			return e
		}
		dir, ok := dirByRepo[e.Repo]
		if !ok {
			e.PRError = "repository not available in workspace"
			return e
		}
		err := inRepo(ctx, e.Repo, e.Branch, func(ctx context.Context) (err error) {
			e.PR, err = find(ctx, dir, e.Branch)
			return err
		})
		if err != nil {
			e.PR, e.PRError = nil, err.Error()
		}
		return e
	})
	copy(entries, attached)
	return nil
}

// validatePattern rejects a malformed glob up front, so that a bad pattern is
// reported even when no worktree exists to match it against.
func validatePattern(pattern string) error {
	if pattern == "" {
		return nil
	}
	if _, err := path.Match(pattern, ""); err != nil {
		return fmt.Errorf("invalid branch pattern %q: %w", pattern, err)
	}
	return nil
}

// matchBranch reports whether branch satisfies pattern. An empty pattern
// matches everything; a non-empty pattern never matches a detached worktree.
func matchBranch(pattern, branch string) (bool, error) {
	if pattern == "" {
		return true, nil
	}
	if branch == "" {
		return false, nil
	}
	// Branch names are always slash-separated, so match with path.Match rather
	// than filepath.Match, whose separator is platform-dependent.
	ok, err := path.Match(pattern, branch)
	if err != nil {
		return false, fmt.Errorf("invalid branch pattern %q: %w", pattern, err)
	}
	return ok, nil
}

// Outcome records what happened to one repository during an operation.
type Outcome struct {
	Repo   string `json:"repo"`
	Branch string `json:"branch,omitempty"`
	Path   string `json:"path,omitempty"`
	Status string `json:"status"` // created, removed, pruned, deleted, skipped, preview, failed
	Detail string `json:"detail,omitempty"`
	// BranchDeleted reports that a removal also deleted the local branch.
	BranchDeleted bool `json:"branch_deleted,omitempty"`
	// Duration is the wall time spent producing the outcome, whatever its
	// status. It is reported as duration_ms on the repository's entry, not in
	// data.
	Duration *time.Duration `json:"-"`
}

// inRepo runs work in a `repo <name>` span, so the git and gh processes it
// starts are attributed to that repository. It is for work that has no single
// outcome per repository (checking each entry of a prune), where timed does
// not fit, so a repository can have one such span per entry; branch, when set,
// tells them apart.
func inRepo(ctx context.Context, repo, branch string, work func(ctx context.Context) error) error {
	ctx, span := telemetry.StartRepo(ctx, repo)
	if branch != "" {
		span.SetAttributes(telemetry.String("xr.worktree.branch", branch))
	}
	err := work(ctx)
	status := "ok"
	if err != nil {
		status = "failed"
	}
	span.EndRepo(status, err)
	return err
}

// timed runs work for one repository inside its span, and records how long it
// took on the outcome it returns. A skipped or preview outcome still took the
// time to decide.
func timed(ctx context.Context, repo string, work func(ctx context.Context) Outcome) Outcome {
	ctx, span := telemetry.StartRepo(ctx, repo)
	start := time.Now()
	o := work(ctx)
	if o.Branch != "" {
		span.SetAttributes(telemetry.String("xr.worktree.branch", o.Branch))
	}
	var err error
	if o.Status == StatusFailed {
		err = errors.New(o.Detail)
	}
	span.EndRepo(o.Status, err)
	d := time.Since(start)
	o.Duration = &d
	return o
}

const (
	StatusCreated = "created"
	StatusRemoved = "removed"
	StatusPruned  = "pruned"
	StatusDeleted = "deleted"
	StatusSkipped = "skipped"
	StatusPreview = "preview"
	StatusFailed  = "failed"
)

// Result aggregates the outcomes of an operation.
type Result struct {
	Outcomes []Outcome `json:"outcomes"`
}

// Counts summarizes outcomes into changed/skipped/failed totals. Previews count
// as skipped, since nothing was written.
func (r *Result) Counts() (changed, skipped, failed int) {
	for _, o := range r.Outcomes {
		switch o.Status {
		case StatusCreated, StatusRemoved, StatusPruned, StatusDeleted:
			changed++
		case StatusFailed:
			failed++
		default:
			skipped++
		}
	}
	return changed, skipped, failed
}

// RepoSummary folds the outcomes of one repository into one entry.
type RepoSummary struct {
	Repo string
	// Status is the most severe status among the repository's outcomes:
	// failed, then the first change (created, removed, pruned, deleted), then
	// preview, then skipped.
	Status string
	// Error joins the details of the failed outcomes, each prefixed with its
	// branch when it has one; empty when none failed.
	Error string
	// Counts is the number of outcomes per status.
	Counts map[string]int
	// Duration is the sum of the outcomes' durations; nil when no outcome
	// carries one.
	Duration *time.Duration
}

// ByRepo returns one summary per repository, in the order each repository
// first appears in Outcomes.
func (r *Result) ByRepo() []RepoSummary {
	var (
		summaries []RepoSummary
		index     = map[string]int{}
		errs      = map[string][]string{}
	)
	for _, o := range r.Outcomes {
		i, ok := index[o.Repo]
		if !ok {
			i = len(summaries)
			index[o.Repo] = i
			summaries = append(summaries, RepoSummary{Repo: o.Repo, Counts: map[string]int{}})
		}
		s := &summaries[i]
		s.Counts[o.Status]++
		if o.Duration != nil {
			total := *o.Duration
			if s.Duration != nil {
				total += *s.Duration
			}
			s.Duration = &total
		}
		if severity(o.Status) > severity(s.Status) {
			s.Status = o.Status
		}
		if o.Status == StatusFailed {
			detail := o.Detail
			if o.Branch != "" {
				detail = o.Branch + ": " + detail
			}
			errs[o.Repo] = append(errs[o.Repo], detail)
		}
	}
	for i := range summaries {
		summaries[i].Error = strings.Join(errs[summaries[i].Repo], "; ")
	}
	return summaries
}

// severity ranks statuses for ByRepo. Changes rank equal, so the first one
// seen is kept.
func severity(status string) int {
	switch status {
	case StatusFailed:
		return 4
	case StatusCreated, StatusRemoved, StatusPruned, StatusDeleted:
		return 3
	case StatusPreview:
		return 2
	case StatusSkipped:
		return 1
	default:
		return 0
	}
}

// AddOptions configures Add.
type AddOptions struct {
	// Create allows creating the branch when it exists neither locally nor on
	// origin. Without it, a missing branch is an error.
	Create bool
	// Base is the start point for a branch created by Create. Empty falls back
	// to the branch configured for the repository in repos.yaml, then HEAD.
	Base   string
	DryRun bool
}

// Add creates a worktree for branch in each of the given repositories.
func (m *Manager) Add(ctx context.Context, branch string, repos []config.Repository, opts AddOptions) (*Result, error) {
	if err := validateBranch(branch); err != nil {
		return nil, err
	}

	result := &Result{}
	for _, repo := range repos {
		result.Outcomes = append(result.Outcomes, timed(ctx, repo.Name, func(ctx context.Context) Outcome { return m.addOne(ctx, branch, repo, opts) }))
	}
	return result, nil
}

func (m *Manager) addOne(ctx context.Context, branch string, repo config.Repository, opts AddOptions) Outcome {
	outcome := Outcome{Repo: repo.Name, Branch: branch}

	dir, err := m.RepoDir(repo)
	if err != nil {
		outcome.Status = StatusFailed
		outcome.Detail = err.Error()
		return outcome
	}

	target := m.PathFor(repo, branch)
	outcome.Path = target
	if err := pathsafe.Inside(m.WorktreesDir(), target); err != nil {
		outcome.Status = StatusFailed
		outcome.Detail = err.Error()
		return outcome
	}

	if _, err := os.Lstat(target); err == nil {
		outcome.Status = StatusSkipped
		outcome.Detail = "worktree directory already exists"
		return outcome
	}

	addOpts, detail, err := m.resolveBranchSource(ctx, dir, repo, branch, opts)
	if err != nil {
		outcome.Status = StatusFailed
		outcome.Detail = err.Error()
		return outcome
	}

	if opts.DryRun {
		outcome.Status = StatusPreview
		outcome.Detail = detail
		return outcome
	}

	if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
		outcome.Status = StatusFailed
		outcome.Detail = fmt.Sprintf("creating parent directory: %v", err)
		return outcome
	}
	if err := git.WorktreeAdd(ctx, dir, target, branch, addOpts); err != nil {
		outcome.Status = StatusFailed
		outcome.Detail = err.Error()
		removeEmptyDirs(m.WorktreesDir(), filepath.Dir(target))
		return outcome
	}

	outcome.Status = StatusCreated
	outcome.Detail = detail
	return outcome
}

// resolveBranchSource decides how the worktree's branch is obtained: checking
// out an existing local branch, branching off origin, or creating a new branch.
func (m *Manager) resolveBranchSource(ctx context.Context, dir string, repo config.Repository, branch string, opts AddOptions) (git.WorktreeAddOptions, string, error) {
	localExists, err := git.RefExists(ctx, dir, "refs/heads/"+branch)
	if err != nil {
		return git.WorktreeAddOptions{}, "", fmt.Errorf("checking local branch: %w", err)
	}
	if localExists {
		return git.WorktreeAddOptions{}, "checkout existing branch", nil
	}

	remoteRef := "origin/" + branch
	remoteExists, err := git.RefExists(ctx, dir, "refs/remotes/"+remoteRef)
	if err != nil {
		return git.WorktreeAddOptions{}, "", fmt.Errorf("checking remote branch: %w", err)
	}
	if remoteExists {
		return git.WorktreeAddOptions{CreateBranch: true, Track: true, Base: remoteRef},
			fmt.Sprintf("track %s", remoteRef), nil
	}

	if !opts.Create {
		return git.WorktreeAddOptions{}, "", fmt.Errorf("branch %q not found locally or on origin (use --create)", branch)
	}

	base := opts.Base
	if base == "" {
		base, err = defaultBase(ctx, dir, repo)
		if err != nil {
			return git.WorktreeAddOptions{}, "", err
		}
	}
	baseExists, err := git.RefExists(ctx, dir, base)
	if err != nil {
		return git.WorktreeAddOptions{}, "", fmt.Errorf("checking base ref: %w", err)
	}
	if !baseExists {
		return git.WorktreeAddOptions{}, "", fmt.Errorf("base ref %q not found", base)
	}
	// A remote-tracking base would otherwise become the new branch's upstream
	// (branch.autoSetupMerge), so pushing it would target the base branch.
	return git.WorktreeAddOptions{CreateBranch: true, Base: base, NoTrack: true},
		fmt.Sprintf("create branch from %s", base), nil
}

// RemoveOptions configures Remove.
type RemoveOptions struct {
	// Force removes a worktree even with uncommitted changes, discarding them.
	Force  bool
	DryRun bool
	// DeleteBranch also deletes the local branch of each removed worktree, as
	// long as its tip is still the Head that List reported.
	DeleteBranch bool
}

// Remove deletes the given worktrees. Unless opts.Force is set, git refuses to
// remove a worktree with uncommitted changes.
func (m *Manager) Remove(ctx context.Context, entries []Entry, opts RemoveOptions) *Result {
	dirByRepo := m.repoDirs(m.Config.Repositories)

	return &Result{Outcomes: perRepo(m.Jobs, entries, func(entry Entry) Outcome {
		return timed(ctx, entry.Repo, func(ctx context.Context) Outcome { return m.removeOne(ctx, entry, dirByRepo, opts) })
	})}
}

func (m *Manager) removeOne(ctx context.Context, entry Entry, dirByRepo map[string]string, opts RemoveOptions) Outcome {
	outcome := Outcome{Repo: entry.Repo, Branch: entry.Branch, Path: entry.Path}
	deleteBranch := opts.DeleteBranch && entry.Branch != ""

	dir, ok := dirByRepo[entry.Repo]
	if !ok {
		outcome.Status = StatusFailed
		outcome.Detail = "repository not available in workspace"
		return outcome
	}

	if opts.DryRun {
		outcome.Status = StatusPreview
		if deleteBranch {
			outcome.Detail = "would also delete branch " + entry.Branch
		}
		return outcome
	}

	if err := git.WorktreeRemove(ctx, dir, entry.Path, opts.Force); err != nil {
		outcome.Status = StatusFailed
		outcome.Detail = err.Error()
		return outcome
	}
	removeEmptyDirs(m.WorktreesDir(), filepath.Dir(entry.Path))

	if deleteBranch {
		if err := git.DeleteBranch(ctx, dir, entry.Branch, entry.Head); err != nil {
			outcome.Status = StatusFailed
			outcome.Detail = fmt.Sprintf("worktree removed, but branch %s was not deleted: %v", entry.Branch, err)
			return outcome
		}
		outcome.BranchDeleted = true
	}

	outcome.Status = StatusRemoved
	return outcome
}

// DeleteBranches deletes the local branches of the given entries, each only
// while its tip is still the Head that Branches reported: a branch that moved
// holds commits nobody judged, so it is kept and reported failed.
func (m *Manager) DeleteBranches(ctx context.Context, entries []Entry, dryRun bool) *Result {
	dirByRepo := m.repoDirs(m.Config.Repositories)

	return &Result{Outcomes: perRepo(m.Jobs, entries, func(entry Entry) Outcome {
		return timed(ctx, entry.Repo, func(ctx context.Context) Outcome {
			outcome := Outcome{Repo: entry.Repo, Branch: entry.Branch}
			dir, ok := dirByRepo[entry.Repo]
			switch {
			case !ok:
				outcome.Status = StatusFailed
				outcome.Detail = "repository not available in workspace"
			case dryRun:
				outcome.Status = StatusPreview
				outcome.Detail = "would delete branch " + entry.Branch
			default:
				if err := git.DeleteBranch(ctx, dir, entry.Branch, entry.Head); err != nil {
					outcome.Status = StatusFailed
					outcome.Detail = err.Error()
				} else {
					outcome.Status = StatusDeleted
				}
			}
			return outcome
		})
	})}
}

// Prune drops administrative entries for worktrees whose directory has been
// deleted outside of git.
func (m *Manager) Prune(ctx context.Context, repos []config.Repository, dryRun bool) *Result {
	return &Result{Outcomes: parallel.Results(len(repos), m.Jobs, func(i int) Outcome {
		return timed(ctx, repos[i].Name, func(ctx context.Context) Outcome { return m.pruneOne(ctx, repos[i], dryRun) })
	})}
}

func (m *Manager) pruneOne(ctx context.Context, repo config.Repository, dryRun bool) Outcome {
	outcome := Outcome{Repo: repo.Name}

	dir, err := m.RepoDir(repo)
	if err != nil {
		outcome.Status = StatusSkipped
		outcome.Detail = err.Error()
		return outcome
	}

	report, err := git.WorktreePrune(ctx, dir, dryRun)
	if err != nil {
		outcome.Status = StatusFailed
		outcome.Detail = err.Error()
		return outcome
	}
	if report == "" {
		outcome.Status = StatusSkipped
		outcome.Detail = "nothing to prune"
		return outcome
	}

	outcome.Detail = fmt.Sprintf("%d stale entry(ies)", len(strings.Split(report, "\n")))
	outcome.Status = StatusPruned
	if dryRun {
		outcome.Status = StatusPreview
	}
	return outcome
}

// FinishOptions selects the ways Finished counts an entry as finished.
type FinishOptions struct {
	// Merged: the branch landed in the repository's default branch on origin.
	Merged bool
	// PRMerged: the branch's latest pull request on GitHub was merged.
	PRMerged bool
	// Closed: the branch's latest pull request was closed without merging.
	Closed bool
}

// Finished is an entry judged finished, with the reason: "merged",
// "pr-merged" or "closed".
type Finished struct {
	Entry  Entry
	Reason string
}

// Finished judges which of entries are finished in the ways opts selects. An
// entry matched in several ways is listed once, with the first reason in the
// order merged, pr-merged, closed. The pull request lookup runs first, so a
// missing or disabled gh fails before anything is judged. Entries without a
// branch are never finished.
//
// A repository that cannot be judged (no origin default branch, a failed
// lookup, a pull request head that cannot be fetched) is reported in skipped
// rather than failing the whole run, and its entries are kept.
func (m *Manager) Finished(ctx context.Context, entries []Entry, opts FinishOptions) ([]Finished, []Outcome, error) {
	var (
		merged, prMerged, closed []Entry
		skipped                  []Outcome
		states                   []string
	)
	if opts.PRMerged {
		states = append(states, github.StateMerged)
	}
	if opts.Closed {
		states = append(states, github.StateClosed)
	}
	if len(states) > 0 {
		finished, s, err := m.pullRequestFinished(ctx, entries, states)
		if err != nil {
			return nil, nil, err
		}
		for _, e := range finished {
			if e.PR.State == github.StateMerged {
				prMerged = append(prMerged, e)
			} else {
				closed = append(closed, e)
			}
		}
		skipped = s
	}
	if opts.Merged {
		mg, s, err := m.mergedEntries(ctx, entries)
		if err != nil {
			return nil, nil, err
		}
		merged = mg
		skipped = append(s, skipped...)
	}

	var out []Finished
	seen := map[string]bool{}
	add := func(entries []Entry, reason string) {
		for _, e := range entries {
			key := e.Repo + "\x00" + e.Branch
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, Finished{Entry: e, Reason: reason})
		}
	}
	add(merged, "merged")
	add(prMerged, "pr-merged")
	add(closed, "closed")
	return out, skipped, nil
}

// reposOf returns the configured repositories that entries belong to, in
// config order.
func (m *Manager) reposOf(entries []Entry) []config.Repository {
	var repos []config.Repository
	for _, repo := range m.Config.Repositories {
		if slices.ContainsFunc(entries, func(e Entry) bool { return e.Repo == repo.Name }) {
			repos = append(repos, repo)
		}
	}
	return repos
}

// mergedEntries returns the entries whose branch has been merged into the
// repository's default branch on origin (origin/<branch from repos.yaml>, else
// origin/HEAD), whether by a merge commit or a squash or rebase merge. A branch
// with commits that did not land, or with no commits of its own, is left out.
// It reflects the last fetch, so run `xr repo sync --update --prune` first.
func (m *Manager) mergedEntries(ctx context.Context, entries []Entry) (merged []Entry, skipped []Outcome, err error) {
	repos := m.reposOf(entries)
	dirByRepo := m.repoDirs(repos)
	targets := map[string]string{}

	type resolved struct {
		target    string
		available bool
		err       error
	}
	defaults := parallel.Results(len(repos), m.Jobs, func(i int) resolved {
		repo := repos[i]
		dir, ok := dirByRepo[repo.Name]
		if !ok {
			return resolved{}
		}
		var target string
		err := inRepo(ctx, repo.Name, "", func(ctx context.Context) (err error) {
			target, err = git.RemoteDefaultRef(ctx, dir, repo.Branch)
			return err
		})
		return resolved{target: target, available: true, err: err}
	})
	for i, repo := range repos {
		if !defaults[i].available {
			continue
		}
		target, err := defaults[i].target, defaults[i].err
		if err != nil {
			return nil, nil, fmt.Errorf("resolving default branch of %s: %w", repo.Name, err)
		}
		if target == "" {
			skipped = append(skipped, Outcome{
				Repo:   repo.Name,
				Status: StatusSkipped,
				Detail: "no origin default branch to compare against (set branch in repos.yaml, or run 'git remote set-head origin --auto')",
			})
			continue
		}
		targets[repo.Name] = target
	}

	// The check only reads the repository (its throwaway commit is an object
	// git writes atomically), so entries of one repository run concurrently too.
	type checked struct {
		merged bool
		err    error
	}
	checks := parallel.Results(len(entries), m.Jobs, func(i int) checked {
		entry := entries[i]
		if entry.Branch == "" {
			return checked{}
		}
		target, ok := targets[entry.Repo]
		if !ok || strings.TrimPrefix(target, "refs/remotes/origin/") == entry.Branch {
			return checked{}
		}
		var isMerged bool
		err := inRepo(ctx, entry.Repo, entry.Branch, func(ctx context.Context) (err error) {
			isMerged, err = git.BranchMerged(ctx, dirByRepo[entry.Repo], entry.Branch, target)
			return err
		})
		return checked{merged: isMerged, err: err}
	})
	for i, entry := range entries {
		if err := checks[i].err; err != nil {
			return nil, nil, fmt.Errorf("checking whether %s/%s is merged: %w", entry.Repo, entry.Branch, err)
		}
		if checks[i].merged {
			merged = append(merged, entry)
		}
	}
	return merged, skipped, nil
}

// pullRequestFinished returns the entries finished by their pull request on
// GitHub: the latest pull request of the branch is in one of states (closed,
// merged), and the entry's tip is contained in that pull request's head, so
// it holds no commit the pull request did not have. A tip behind the head
// counts, since review commits are often pushed from elsewhere; a head missing
// locally is fetched from origin (git.ContainedInPullHead). Branches with no
// pull request, or another state, are left out.
//
// It fails as a whole only when gh cannot be used. A failed lookup or fetch
// keeps the entry and is reported in skipped, once per repository and message.
func (m *Manager) pullRequestFinished(ctx context.Context, entries []Entry, states []string) (finished []Entry, skipped []Outcome, err error) {
	// AttachPullRequests fills in the slice it is given; the caller's entries
	// stay as they were.
	entries = slices.Clone(entries)
	if err := m.AttachPullRequests(ctx, entries); err != nil {
		return nil, nil, err
	}

	dirByRepo := m.repoDirs(m.reposOf(entries))
	reported := map[string]bool{}
	skip := func(repo, detail string) {
		key := repo + "\x00" + detail
		if reported[key] {
			return
		}
		reported[key] = true
		skipped = append(skipped, Outcome{Repo: repo, Status: StatusSkipped, Detail: detail})
	}
	// The check may fetch the pull request's head, so it goes through perRepo.
	type checked struct {
		ran       bool
		contained bool
		err       error
	}
	checks := perRepo(m.Jobs, entries, func(e Entry) checked {
		if e.PRError != "" || e.PR == nil || !slices.Contains(states, e.PR.State) {
			return checked{}
		}
		var contained bool
		err := inRepo(ctx, e.Repo, e.Branch, func(ctx context.Context) (err error) {
			contained, err = git.ContainedInPullHead(ctx, dirByRepo[e.Repo], e.Head, e.PR.Number, e.PR.Head)
			return err
		})
		return checked{ran: true, contained: contained, err: err}
	})
	for i, e := range entries {
		if e.PRError != "" {
			skip(e.Repo, "pull request lookup failed: "+e.PRError)
			continue
		}
		c := checks[i]
		if !c.ran {
			continue
		}
		if c.err != nil {
			skip(e.Repo, fmt.Sprintf("pull request #%d head not available: %v", e.PR.Number, c.err))
			continue
		}
		if c.contained {
			finished = append(finished, e)
		}
	}
	return finished, skipped, nil
}

// defaultBase is where --create starts a branch when --base is not given:
// git.DefaultBase, else HEAD. When the branch is on origin this is the ref
// `xr worktree prune --merged` compares against.
func defaultBase(ctx context.Context, dir string, repo config.Repository) (string, error) {
	base, err := git.DefaultBase(ctx, dir, repo.Branch)
	if err != nil {
		return "", err
	}
	if base == "" {
		return "HEAD", nil
	}
	return base, nil
}

func validateBranch(branch string) error {
	branch = strings.TrimSpace(branch)
	if branch == "" {
		return errors.New("branch name is required")
	}
	if filepath.IsAbs(branch) || strings.HasPrefix(branch, "~") {
		return fmt.Errorf("invalid branch name %q", branch)
	}
	// A leading dash would reach git as an option rather than a branch name.
	if strings.HasPrefix(branch, "-") {
		return fmt.Errorf("invalid branch name %q", branch)
	}
	for _, part := range strings.Split(filepath.ToSlash(branch), "/") {
		if part == "." || part == ".." || part == "" {
			return fmt.Errorf("invalid branch name %q", branch)
		}
	}
	return nil
}

// resolvePath makes p absolute and resolves symlinks when the path exists.
func resolvePath(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved, nil
	}
	return abs, nil
}

// removeEmptyDirs deletes empty directories from dir upwards, stopping at (and
// keeping) root. It cleans up the intermediate directories of nested branch
// names such as feature/foo.
func removeEmptyDirs(root, dir string) {
	// git reports worktree paths with symlinks resolved, so resolve both sides
	// before comparing them.
	absRoot, err := resolvePath(root)
	if err != nil {
		return
	}
	current, err := resolvePath(dir)
	if err != nil {
		return
	}
	for current != absRoot {
		if err := pathsafe.Inside(absRoot, current); err != nil {
			return
		}
		if err := os.Remove(current); err != nil {
			return // not empty, or gone already
		}
		current = filepath.Dir(current)
	}
}
