package workspace

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kohbis/xr/internal/config"
	"github.com/kohbis/xr/internal/git"
	"github.com/kohbis/xr/internal/output"
	"github.com/kohbis/xr/internal/parallel"
	"github.com/kohbis/xr/internal/pathsafe"
	"github.com/kohbis/xr/internal/telemetry"
)

type Workspace struct {
	Config *config.Config
	Root   string

	// Printer receives the progress of Init, Add, Remove and CreateGitignore.
	// It defaults to the process streams; callers that must keep stdout clean
	// (JSON output, tests) inject their own.
	Printer *output.SyncPrinter
}

func New(root string, cfg *config.Config) *Workspace {
	return &Workspace{Root: root, Config: cfg}
}

func (w *Workspace) printer() *output.SyncPrinter {
	if w.Printer == nil {
		w.Printer = output.NewSyncPrinter(os.Stdout, os.Stderr)
	}
	return w.Printer
}

func (w *Workspace) Init(ctx context.Context) error {
	if err := os.MkdirAll(w.Root, 0755); err != nil {
		return fmt.Errorf("creating workspace directory: %w", err)
	}

	wsDir := filepath.Join(w.Root, w.Config.Workspace)
	if err := os.MkdirAll(wsDir, 0755); err != nil {
		return fmt.Errorf("creating repos directory: %w", err)
	}

	if len(w.Config.Repositories) == 0 {
		if err := w.createReadme(); err != nil {
			return fmt.Errorf("creating README: %w", err)
		}
		return nil
	}

	for _, repo := range w.Config.Repositories {
		if err := w.addRepo(ctx, repo, wsDir); err != nil {
			return fmt.Errorf("adding repo %s: %w", repo.Name, err)
		}
	}

	return nil
}

func (w *Workspace) CreateGitignore(ignoreWorkspace bool) error {
	gitignorePath := filepath.Join(w.Root, ".gitignore")

	existing, _ := os.ReadFile(gitignorePath)
	entry := strings.TrimPrefix(w.Config.Workspace, "./") + "/"

	p := w.printer()
	if ignoreWorkspace {
		if containsLine(string(existing), entry) {
			p.Skip(fmt.Sprintf("%s is already in .gitignore", entry))
			return nil
		}
		content := string(existing)
		if len(content) > 0 && !strings.HasSuffix(content, "\n") {
			content += "\n"
		}
		content += entry + "\n"
		p.Action(fmt.Sprintf("adding %s to .gitignore", entry))
		return os.WriteFile(gitignorePath, []byte(content), 0644)
	}

	p.Skip(".gitignore unchanged")
	return nil
}

func containsLine(content, line string) bool {
	normalized := normalizeGitignoreLine(line)
	for _, l := range strings.Split(content, "\n") {
		if normalizeGitignoreLine(strings.TrimSpace(l)) == normalized {
			return true
		}
	}
	return false
}

func normalizeGitignoreLine(s string) string {
	s = strings.TrimPrefix(s, "./")
	s = strings.TrimPrefix(s, "/")
	return s
}

func (w *Workspace) createReadme() error {
	readmePath := filepath.Join(w.Root, "README.md")
	if _, err := os.Stat(readmePath); err == nil {
		return nil // already exists
	}
	content := "# Workspace\n\nInitialized by xr. Edit `repos.yaml` to add repositories, then run `xr init`.\n"
	w.printer().Action("creating README.md")
	return os.WriteFile(readmePath, []byte(content), 0644)
}

func (w *Workspace) addRepo(ctx context.Context, repo config.Repository, wsDir string) error {
	destPath := filepath.Join(wsDir, repo.Path)
	if repo.IsSymlink() {
		return w.addSymlink(repo, destPath)
	}
	return w.addClone(ctx, repo, destPath)
}

// Add adds a single repository to the workspace.
func (w *Workspace) Add(ctx context.Context, repo config.Repository) error {
	wsDir := filepath.Join(w.Root, w.Config.Workspace)
	if err := os.MkdirAll(wsDir, 0755); err != nil {
		return fmt.Errorf("creating workspace directory: %w", err)
	}
	return w.addRepo(ctx, repo, wsDir)
}

func (w *Workspace) addSymlink(repo config.Repository, destPath string) error {
	p := w.printer()
	p.Header(repo.Name, "symlink")
	if _, err := os.Lstat(destPath); err == nil {
		p.Skip("already exists")
		return nil
	}
	p.Action(fmt.Sprintf("linking to %s", config.ExpandTilde(repo.Source)))
	if err := createSymlink(repo, destPath); err != nil {
		return err
	}
	p.OK("symlink created")
	return nil
}

// createSymlink links destPath to the repository source. It assumes destPath
// does not exist yet and emits no progress output of its own.
func createSymlink(repo config.Repository, destPath string) error {
	if err := os.MkdirAll(filepath.Dir(destPath), 0755); err != nil {
		return fmt.Errorf("creating parent directory: %w", err)
	}
	if err := os.Symlink(config.ExpandTilde(repo.Source), destPath); err != nil {
		return fmt.Errorf("creating symlink: %w", err)
	}
	return nil
}

func (w *Workspace) addClone(ctx context.Context, repo config.Repository, destPath string) error {
	p := w.printer()
	p.Header(repo.Name, "clone")
	if _, err := os.Stat(destPath); err == nil {
		p.Skip("already exists")
		return nil
	}

	p.Action(fmt.Sprintf("cloning from %s", repo.Source))
	if err := w.cloneRepo(ctx, repo, destPath, p.Writer(), p.ErrWriter()); err != nil {
		return err
	}
	p.OK("cloned")
	return nil
}

// cloneRepo clones the repository into destPath, streaming git's own progress
// to stdout and stderr. It assumes destPath does not exist yet and emits no
// progress output of its own.
func (w *Workspace) cloneRepo(ctx context.Context, repo config.Repository, destPath string, stdout, stderr io.Writer) error {
	if repo.Source == "" {
		return fmt.Errorf("no source configured")
	}

	if err := os.MkdirAll(filepath.Dir(destPath), 0755); err != nil {
		return fmt.Errorf("creating parent directory: %w", err)
	}

	args := []string{"clone"}
	if repo.Branch != "" {
		args = append(args, "-b", repo.Branch)
	}
	args = append(args, repo.Source, destPath)

	if err := git.RunWithIO(ctx, w.Root, stdout, stderr, args...); err != nil {
		return fmt.Errorf("git clone: %w", err)
	}

	return nil
}

// Remove removes the given repositories from the workspace filesystem.
// The removal method depends on the repository type.
func (w *Workspace) Remove(repos []config.Repository) error {
	wsDir := filepath.Join(w.Root, w.Config.Workspace)

	for _, repo := range repos {
		destPath := filepath.Join(wsDir, repo.Path)
		if err := pathsafe.Inside(wsDir, destPath); err != nil {
			return fmt.Errorf("unsafe path for %s: %w", repo.Name, err)
		}
		var err error
		if repo.IsSymlink() {
			err = w.removeSymlink(repo, destPath)
		} else {
			err = w.removeClone(repo, destPath)
		}
		if err != nil {
			return fmt.Errorf("removing %s: %w", repo.Name, err)
		}
	}

	return nil
}

func (w *Workspace) removeSymlink(repo config.Repository, destPath string) error {
	p := w.printer()
	p.Header(repo.Name, "symlink")
	info, err := os.Lstat(destPath)
	if os.IsNotExist(err) {
		p.Skip("already removed")
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return fmt.Errorf("%s exists but is not a symlink", destPath)
	}
	p.Action("removing symlink")
	if err := os.Remove(destPath); err != nil {
		return err
	}
	p.OK("removed")
	return nil
}

func (w *Workspace) removeClone(repo config.Repository, destPath string) error {
	p := w.printer()
	p.Header(repo.Name, "clone")
	if _, err := os.Stat(destPath); os.IsNotExist(err) {
		p.Skip("already removed")
		return nil
	}
	p.Action("removing clone")
	if err := os.RemoveAll(destPath); err != nil {
		return err
	}
	p.OK("removed")
	return nil
}

// ScanResult is the outcome of ScanRepos: the repositories detected, plus
// warnings about entries that were skipped or only partially detected. The
// warnings are returned rather than printed so the caller decides how, and
// whether, to show them.
type ScanResult struct {
	Repos    []config.Repository
	Warnings []string
}

// ScanRepos scans the workspace directory and detects repositories.
func (w *Workspace) ScanRepos(ctx context.Context) (*ScanResult, error) {
	wsDir := filepath.Join(w.Root, w.Config.Workspace)
	entries, err := os.ReadDir(wsDir)
	if err != nil {
		return nil, fmt.Errorf("reading workspace directory: %w", err)
	}

	result := &ScanResult{}
	for _, entry := range entries {
		repo, err := detectRepo(ctx, wsDir, entry)
		if err != nil {
			result.Warnings = append(result.Warnings, fmt.Sprintf("skipping %s: %v", entry.Name(), err))
			continue
		}
		if repo == nil {
			continue
		}
		if repo.Source == "" {
			result.Warnings = append(result.Warnings, fmt.Sprintf("%s: no origin remote found, source will be empty", repo.Name))
		}
		result.Repos = append(result.Repos, *repo)
	}
	return result, nil
}

func detectRepo(ctx context.Context, wsDir string, entry os.DirEntry) (*config.Repository, error) {
	name := entry.Name()
	path := filepath.Join(wsDir, name)

	info, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("lstat: %w", err)
	}

	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(path)
		if err != nil {
			return nil, fmt.Errorf("readlink: %w", err)
		}
		return &config.Repository{
			Name:   name,
			Path:   name,
			Type:   config.RepoTypeSymlink,
			Source: target,
		}, nil
	}

	if !entry.IsDir() {
		return nil, nil
	}

	gitPath := filepath.Join(path, ".git")
	if _, err := os.Stat(gitPath); err != nil {
		return nil, nil
	}

	source, _ := git.RemoteURL(ctx, path)
	branch := gitCurrentBranch(ctx, path)

	return &config.Repository{
		Name:   name,
		Path:   name,
		Type:   config.RepoTypeClone,
		Source: source,
		Branch: branch,
	}, nil
}

func gitCurrentBranch(ctx context.Context, dir string) string {
	branch, err := git.CurrentBranch(ctx, dir)
	if err != nil {
		return ""
	}
	return branch
}

// SyncOptions configures behavior of Sync.
type SyncOptions struct {
	Pull   bool // pull latest changes after switching branch
	Fetch  bool // fetch from remote before switching branch
	Prune  bool // prune deleted remote branches during fetch
	DryRun bool // show what would be done, perform no actions

	// CloneMissing materializes repositories that are absent from the workspace
	// directory: clone repos are cloned, symlink repos are linked. Without it a
	// missing repository is skipped. This is what makes an unattended bootstrap
	// from repos.yaml possible, since xr init is interactive only.
	CloneMissing bool

	// CreateBranchIfMissing creates a local branch when checkout fails and the
	// remote tracking branch is also unavailable. The branch is created from the
	// current HEAD.
	CreateBranchIfMissing bool

	// AllowDirty controls behavior when the working tree is dirty and sync would
	// change branches or pull. When false, the repo is skipped unless ConfirmDirty
	// returns true.
	AllowDirty bool

	// ConfirmDirty is an optional callback used to decide whether to proceed when
	// the working tree is dirty and sync would be disruptive (checkout/pull).
	// Return true to proceed, false to skip.
	ConfirmDirty func(repo config.Repository, reason string) (bool, error)

	// ConfirmCheckout is an optional callback used to confirm switching branches.
	// Return true to proceed with checkout, false to skip the repo.
	ConfirmCheckout func(repo config.Repository, fromBranch, toBranch string) (bool, error)

	// Jobs is the number of repositories synced concurrently. Values below 2 sync
	// sequentially, streaming each repository's output as it happens. Above that,
	// output is buffered per repository and flushed in configuration order, so the
	// result reads the same but appears in bursts.
	//
	// Sync falls back to sequential whenever ConfirmDirty or ConfirmCheckout is
	// set, since prompts read from stdin and must not interleave.
	Jobs int

	// Quiet suppresses all progress output, including git's own. The outcome
	// of each repository is still recorded in SyncResult.Repos, for callers
	// rendering JSON.
	Quiet bool
}

// Repository sync statuses reported in SyncOutcome.Status.
const (
	SyncStatusSynced  = "synced"
	SyncStatusSkipped = "skipped"
	SyncStatusFailed  = "failed"
)

// SyncOutcome records what happened to one repository during Sync.
type SyncOutcome struct {
	Name   string `json:"name"`
	Type   string `json:"type"`
	Status string `json:"status"` // synced, skipped, failed
	// Detail is the skip reason or the error message, when applicable.
	Detail string `json:"detail,omitempty"`
	// Steps are the progress lines the repository produced, in order, so a
	// machine-readable report carries the same information as the terminal.
	Steps []output.SyncEvent `json:"steps"`
	// Duration is the wall time spent syncing the repository, including any
	// prompt wait. It is reported as duration_ms on the
	// repository's entry, not in data. It is nil only for a repository that is
	// missing from the workspace, which xr did nothing for; a skipped
	// repository (dirty, declined, preview, no branch) still did work.
	Duration *time.Duration `json:"-"`
}

// SyncResult holds the outcome of a Sync operation.
type SyncResult struct {
	Synced  int
	Skipped int
	Failed  int
	Repos   []SyncOutcome
}

// record counts a repository outcome.
func (r *SyncResult) record(o SyncOutcome) {
	r.Repos = append(r.Repos, o)
	switch o.Status {
	case SyncStatusFailed:
		r.Failed++
	case SyncStatusSkipped:
		r.Skipped++
	default:
		r.Synced++
	}
}

// Sync synchronizes repositories to match repos.yaml configuration.
// For each repository, it switches to the configured branch and optionally
// fetches/pulls latest changes. Repositories are synced concurrently when
// opts.Jobs allows it; see SyncOptions.Jobs.
func (w *Workspace) Sync(ctx context.Context, repoNames []string, opts SyncOptions) (*SyncResult, error) {
	wsDir := filepath.Join(w.Root, w.Config.Workspace)

	targets := w.Config.Select(repoNames)

	outcomes := make([]SyncOutcome, len(targets))

	var stdout, stderr io.Writer = os.Stdout, os.Stderr
	if opts.Quiet {
		stdout, stderr = io.Discard, io.Discard
	}
	parallel.Run(len(targets), w.syncJobs(opts, len(targets)), stdout, stderr,
		func(i int, out, errW io.Writer) {
			p := output.NewSyncPrinter(out, errW)
			start := time.Now()
			rctx, span := telemetry.StartRepo(ctx, targets[i].Name)
			skipped, missing, err := w.syncRepo(rctx, targets[i], wsDir, opts, p)
			outcomes[i] = syncOutcome(targets[i], skipped, err, p.Events())
			span.EndRepo(outcomes[i].Status, err)
			if !missing {
				d := time.Since(start)
				outcomes[i].Duration = &d
			}
		})

	result := &SyncResult{}
	for _, o := range outcomes {
		result.record(o)
	}
	return result, nil
}

// syncOutcome summarizes one repository's sync from its result and the
// progress it printed.
func syncOutcome(repo config.Repository, skipped bool, err error, steps []output.SyncEvent) SyncOutcome {
	if steps == nil {
		steps = []output.SyncEvent{}
	}
	o := SyncOutcome{Name: repo.Name, Type: string(repo.Type), Status: SyncStatusSynced, Steps: steps}
	switch {
	case err != nil:
		o.Status = SyncStatusFailed
		o.Detail = err.Error()
	case skipped:
		o.Status = SyncStatusSkipped
		// The skip reason is the last skip line the repository printed.
		for i := len(steps) - 1; i >= 0; i-- {
			if steps[i].Kind == output.SyncEventSkip {
				o.Detail = steps[i].Message
				break
			}
		}
	}
	return o
}

// syncJobs resolves the effective worker count for n repositories.
func (w *Workspace) syncJobs(opts SyncOptions, n int) int {
	// Prompts read from stdin, so they cannot run from concurrent workers.
	if opts.ConfirmDirty != nil || opts.ConfirmCheckout != nil {
		return 1
	}
	return parallel.Jobs(opts.Jobs, n)
}

// syncRepo syncs one repository, reporting failures through p. It returns
// whether the repository was skipped, whether it was skipped because it is
// missing from the workspace (xr did nothing for it), and any error, all
// already reflected in the printed output.
func (w *Workspace) syncRepo(ctx context.Context, repo config.Repository, wsDir string, opts SyncOptions, p *output.SyncPrinter) (skipped, missing bool, err error) {
	destPath := filepath.Join(wsDir, repo.Path)

	if repo.IsSymlink() {
		skipped, missing, err = w.syncSymlink(ctx, repo, destPath, opts, p)
	} else {
		skipped, missing, err = w.syncClone(ctx, repo, destPath, opts, p)
	}
	if err != nil {
		p.Fail(fmt.Sprintf("%v", err))
	}
	return skipped, missing, err
}

func (w *Workspace) syncSymlink(ctx context.Context, repo config.Repository, destPath string, opts SyncOptions, p *output.SyncPrinter) (bool, bool, error) {
	p.Header(repo.Name, "symlink")

	info, err := os.Lstat(destPath)
	switch {
	case err != nil && !opts.CloneMissing:
		p.Skip("missing (use --clone-missing or run 'xr init')")
		return true, true, nil
	case err != nil && opts.DryRun:
		p.Action(fmt.Sprintf("preview: would link to %s", config.ExpandTilde(repo.Source)))
		p.Skip("preview")
		return true, false, nil
	case err != nil:
		p.Action(fmt.Sprintf("linking to %s", config.ExpandTilde(repo.Source)))
		if err := createSymlink(repo, destPath); err != nil {
			return false, false, err
		}
		p.OK("symlink created")
	default:
		if info.Mode()&os.ModeSymlink == 0 {
			return false, false, fmt.Errorf("%s exists but is not a symlink", destPath)
		}
	}

	// Resolve symlink target to operate on the actual directory
	realPath, err := filepath.EvalSymlinks(destPath)
	if err != nil {
		return false, false, fmt.Errorf("resolving symlink: %w", err)
	}

	// Check if the target is a git repository
	if _, err := os.Stat(filepath.Join(realPath, ".git")); os.IsNotExist(err) {
		p.Skip("not a git repository")
		return true, false, nil
	}

	// No branch configured — nothing to sync
	if repo.Branch == "" && !opts.Fetch && !opts.Pull {
		p.Skip("no branch configured")
		return true, false, nil
	}

	skipped, err := w.syncGitRepo(ctx, repo, realPath, opts, p)
	return skipped, false, err
}

func (w *Workspace) syncClone(ctx context.Context, repo config.Repository, destPath string, opts SyncOptions, p *output.SyncPrinter) (bool, bool, error) {
	p.Header(repo.Name, "clone")

	if _, err := os.Stat(destPath); os.IsNotExist(err) {
		if !opts.CloneMissing {
			p.Skip("missing (use --clone-missing or run 'xr init')")
			return true, true, nil
		}
		if opts.DryRun {
			p.Action(fmt.Sprintf("preview: would clone %s", repo.Source))
			p.Skip("preview")
			return true, false, nil
		}
		p.Action(fmt.Sprintf("cloning from %s", repo.Source))
		if err := w.cloneRepo(ctx, repo, destPath, p.Writer(), p.ErrWriter()); err != nil {
			return false, false, err
		}
		// A fresh clone is already on the configured branch and up to date, so
		// there is nothing left for syncGitRepo to do.
		p.OK("cloned")
		return false, false, nil
	}

	skipped, err := w.syncGitRepo(ctx, repo, destPath, opts, p)
	return skipped, false, err
}

// syncGitRepo performs fetch, checkout, and pull on a git repository directory.
// It reports whether the repository was skipped: a prompt declined the work, a
// dirty tree blocked it, or it was a dry run.
func (w *Workspace) syncGitRepo(ctx context.Context, repo config.Repository, dir string, opts SyncOptions, p *output.SyncPrinter) (bool, error) {
	currentBranch := gitCurrentBranch(ctx, dir)
	needsCheckout := repo.Branch != "" && currentBranch != repo.Branch

	skipped, err := confirmSync(ctx, repo, dir, currentBranch, needsCheckout, opts, p)
	if err != nil || skipped {
		return skipped, err
	}

	if opts.DryRun {
		previewSync(repo, currentBranch, needsCheckout, opts, p)
		return true, nil
	}

	if opts.Fetch {
		if err := fetchOrigin(ctx, dir, opts, p); err != nil {
			return false, err
		}
	}

	if repo.Branch != "" {
		if opts.CreateBranchIfMissing && !opts.Fetch {
			return false, fmt.Errorf("create-branch-if-missing requires fetch")
		}
		if err := switchToBranch(ctx, dir, repo, currentBranch, opts, p); err != nil {
			return false, err
		}
	}

	if opts.Pull {
		if err := pullBranch(ctx, dir, repo, opts.Fetch, p); err != nil {
			return false, err
		}
	}

	return false, nil
}

// confirmSync applies the two gates that stop a repository before any git
// command runs: the checkout prompt and a dirty working tree.
func confirmSync(ctx context.Context, repo config.Repository, dir, currentBranch string, needsCheckout bool, opts SyncOptions, p *output.SyncPrinter) (bool, error) {
	// Before prompting, so a repository git cannot inspect fails without first
	// asking about work that will not happen.
	dirty, err := git.IsDirty(ctx, dir)
	if err != nil {
		return false, err
	}

	if needsCheckout && opts.ConfirmCheckout != nil && !opts.DryRun {
		ok, err := opts.ConfirmCheckout(repo, currentBranch, repo.Branch)
		if err != nil {
			return false, err
		}
		if !ok {
			p.Skip("checkout skipped")
			return true, nil
		}
	}

	// Only checkout and pull can lose uncommitted work.
	blocked := dirty && (needsCheckout || opts.Pull) && !opts.AllowDirty
	if !blocked {
		return false, nil
	}

	if opts.ConfirmDirty == nil {
		p.Skip("dirty; skipped (use --allow-dirty)")
		return true, nil
	}
	ok, err := opts.ConfirmDirty(repo, dirtyReason(needsCheckout, opts.Pull))
	if err != nil {
		return false, err
	}
	if !ok {
		p.Skip("dirty; skipped")
		return true, nil
	}
	return false, nil
}

// dirtyReason tells the prompt what is at stake.
func dirtyReason(needsCheckout, needsPull bool) string {
	switch {
	case needsCheckout && needsPull:
		return "dirty working tree (would checkout and pull)"
	case needsCheckout:
		return "dirty working tree (would checkout)"
	default:
		return "dirty working tree (would pull)"
	}
}

// previewSync reports what a sync would do, without running any of it.
func previewSync(repo config.Repository, currentBranch string, needsCheckout bool, opts SyncOptions, p *output.SyncPrinter) {
	if opts.Fetch {
		if opts.Prune {
			p.Action("preview: would fetch origin --prune")
		} else {
			p.Action("preview: would fetch origin")
		}
	}
	if needsCheckout {
		p.Action(fmt.Sprintf("preview: would checkout %s", repo.Branch))
	}
	if opts.Pull {
		branch := repo.Branch
		if branch == "" {
			branch = currentBranch
		}
		if branch == "" {
			p.Fail("preview: could not determine branch for pull")
		} else {
			p.Action(fmt.Sprintf("preview: would pull origin/%s", branch))
		}
	}
	p.Skip("preview")
}

func fetchOrigin(ctx context.Context, dir string, opts SyncOptions, p *output.SyncPrinter) error {
	args := []string{"fetch", "origin"}
	if opts.Prune {
		args = append(args, "--prune")
	}
	p.Action("fetching from origin")
	if err := git.RunQuiet(ctx, dir, args...); err != nil {
		return fmt.Errorf("fetch: %w", err)
	}
	return nil
}

func switchToBranch(ctx context.Context, dir string, repo config.Repository, currentBranch string, opts SyncOptions, p *output.SyncPrinter) error {
	if currentBranch == repo.Branch {
		p.OK(fmt.Sprintf("already on %s", repo.Branch))
		return nil
	}
	p.Action(fmt.Sprintf("switching %s → %s", currentBranch, repo.Branch))
	if err := checkoutBranch(ctx, dir, repo, opts); err != nil {
		return err
	}
	p.OK(fmt.Sprintf("switched to %s", repo.Branch))
	return nil
}

// checkoutBranch checks out repo.Branch, falling back to branching off
// origin/<branch> and, with CreateBranchIfMissing, off HEAD.
//
// A fallback that does not work out reports the original checkout failure, not
// its own: that first error says why the branch would not check out, and the
// rest are attempts to recover from it.
func checkoutBranch(ctx context.Context, dir string, repo config.Repository, opts SyncOptions) error {
	err := git.RunQuiet(ctx, dir, "checkout", repo.Branch)
	if err == nil {
		return nil
	}
	checkoutFailed := fmt.Errorf("checkout %s: %w", repo.Branch, err)

	remoteExists, rerr := git.RefExists(ctx, dir, "refs/remotes/origin/"+repo.Branch)
	if rerr != nil {
		return checkoutFailed
	}
	if remoteExists {
		if err := git.RunQuiet(ctx, dir, "checkout", "-b", repo.Branch, "--track", "origin/"+repo.Branch); err != nil {
			return checkoutFailed
		}
		return nil
	}

	if !opts.CreateBranchIfMissing {
		return checkoutFailed
	}
	// --create-branch-if-missing is for a missing branch, so a local one that
	// exists yet refused to check out must not be papered over.
	localExists, lerr := git.RefExists(ctx, dir, "refs/heads/"+repo.Branch)
	if lerr != nil || localExists {
		return checkoutFailed
	}
	if err := git.RunQuiet(ctx, dir, "checkout", "-b", repo.Branch); err != nil {
		return fmt.Errorf("create branch %s: %w", repo.Branch, err)
	}
	return nil
}

// pullBranch pulls the configured branch, or the checked-out one when
// repos.yaml names none. An undeterminable branch is a failed step, not a
// failed sync.
//
// After fetchOrigin (fetched), origin/<branch> is already current, so the pull
// reads it from the local repository rather than asking origin again: the
// second round trip cost as much as the fetch. It is still a git pull, so
// pull.rebase, pull.ff and the branch's own settings apply as before. A branch
// the fetch did not bring in (a remote whose refspec leaves it out) is pulled
// from origin.
func pullBranch(ctx context.Context, dir string, repo config.Repository, fetched bool, p *output.SyncPrinter) error {
	branch := repo.Branch
	if branch == "" {
		branch = gitCurrentBranch(ctx, dir)
	}
	if branch == "" {
		p.Fail("could not determine branch for pull")
		return nil
	}
	p.Action(fmt.Sprintf("pulling origin/%s", branch))
	args := []string{"pull", "origin", branch}
	if fetched {
		tracking := "refs/remotes/origin/" + branch
		exists, err := git.RefExists(ctx, dir, tracking)
		if err != nil {
			return fmt.Errorf("pull origin/%s: %w", branch, err)
		}
		if exists {
			args = []string{"pull", ".", tracking}
		}
	}
	if err := git.RunQuiet(ctx, dir, args...); err != nil {
		return fmt.Errorf("pull origin/%s: %w", branch, err)
	}
	p.OK("up to date")
	return nil
}
