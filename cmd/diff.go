package cmd

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/kohbis/xr/internal/config"
	"github.com/kohbis/xr/internal/diff"
	"github.com/kohbis/xr/internal/exitcode"
	"github.com/kohbis/xr/internal/output"
	"github.com/kohbis/xr/internal/parallel"
	"github.com/kohbis/xr/internal/shellcomp"
	"github.com/spf13/cobra"
)

var (
	diffRepo     []string
	diffTags     []string
	diffJSON     bool
	diffReport   string
	diffJobs     int
	diffWorktree string
	diffFromBase bool
)

var diffCmd = &cobra.Command{
	Use:     "diff",
	Short:   "Run git diff across repositories",
	GroupID: "cross",
	Long: `Run git diff in each repository (pager disabled). Pass extra arguments
after -- to git (e.g. "xr diff -- --stat").

Other comparison modes are subcommands:
  xr diff file <path>      unified diff of one path across repos
  xr diff pattern <regex>  show where a pattern appears per repo
  xr diff history <query>  search git commit messages across repos

Limit repos with --repo / -r or --tag / -t on any diff command. --worktree
runs the mode in worktrees instead of the workspace checkouts: those of the
selected repositories whose branch matches the glob, as listed by
'xr worktree list -b'. Each worktree is reported as <repo>@<branch>.

Like git diff, this shows uncommitted, unstaged changes. --from-base shows
everything done on the branch instead: committed, staged and unstaged changes
since it left its base. The base is resolved per repository: origin/<branch> of
the branch in repos.yaml, else that local branch; with no branch configured, the
branch origin/HEAD points to. Run 'xr repo sync --update' first so origin is
current. Untracked files are not shown.

With --json each repository is changed, unchanged or failed, and data.diffs holds
what git printed for it: the diff in output, any warning in stderr.

Examples:
  xr diff
  xr diff -- --stat
  xr diff -- --name-only
  xr diff -r project-a
  xr diff -t backend
  xr diff --worktree 'feat-x*' -- --stat
  xr diff --worktree 'feat-x*' --from-base
  xr diff --worktree 'feat-x*' --from-base --json
  xr diff file go.mod
  xr diff pattern "version" -r project-a
  xr diff history "fix:" --json`,
	RunE: runDiffGit,
}

var diffFileCmd = &cobra.Command{
	Use:   "file <path>",
	Short: "Compare a file path across repositories",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runDiffFile(cmd.Context(), args[0])
	},
}

var diffPatternCmd = &cobra.Command{
	Use:   "pattern <regex>",
	Short: "Show where a pattern appears in each repository",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runDiffPattern(cmd, args[0])
	},
}

var diffHistoryCmd = &cobra.Command{
	Use:   "history <query>",
	Short: "Search git commit messages across repositories",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runDiffHistory(cmd, args[0])
	},
}

func registerDiffRepoFlag(cmd *cobra.Command) {
	cmd.Flags().StringArrayVarP(&diffRepo, "repo", "r", nil, "limit to repo names")
	cmd.Flags().StringArrayVarP(&diffTags, "tag", "t", nil, "limit to repos with any of these tags (repeatable)")
	cobra.CheckErr(cmd.RegisterFlagCompletionFunc("repo", shellcomp.CompleteRepoNames))
	cobra.CheckErr(cmd.RegisterFlagCompletionFunc("tag", shellcomp.CompleteTags))
	cmd.Flags().IntVarP(&diffJobs, "jobs", "j", 1, "number of repositories to scan concurrently")
	registerWorktreeFlag(cmd, &diffWorktree, "scan")
}

func registerDiffOutputFlags(cmd *cobra.Command) {
	cmd.Flags().BoolVar(&diffJSON, "json", false, "output in JSON format")
	cmd.Flags().StringVar(&diffReport, "report", "", "write JSON report to file")
}

// loadDiffWorkspace also validates --jobs, since every diff mode goes through
// it before scanning repositories. The returned filter is what the diff
// functions apply as --repo: with --worktree it is already applied.
func loadDiffWorkspace(ctx context.Context) (*config.Config, string, []string, error) {
	if err := parallel.ValidateJobs(diffJobs); err != nil {
		return nil, "", nil, err
	}
	cfg, err := config.LoadCommand(rootCmd)
	if err != nil {
		return nil, "", nil, err
	}
	cfg = cfg.WithTags(diffTags)
	return resolveTargets(ctx, cfg, diffRepo, diffWorktree)
}

// scanRepoResult classifies one repository of a diff scan. okStatus is the
// command's own word for a repository with matches — "matched" for pattern,
// "ok" for history — which differ only because both are already --json output.
func scanRepoResult(repo string, matches int, errMsg, okStatus string, took time.Duration) output.RepoResult {
	status := okStatus
	switch {
	case errMsg != "":
		status = output.StatusFailed
	case matches == 0:
		status = "no_matches"
	}
	return output.RepoResult{
		Name:    repo,
		Status:  status,
		Error:   errMsg,
		Metrics: map[string]int{"matches": matches},
		// Every repository listed here was scanned.
		DurationMS: output.Millis(took),
	}
}

func writeDiffResult(result output.CommandResult) error {
	if diffReport != "" {
		if err := output.WriteJSONFile(diffReport, result); err != nil {
			return fmt.Errorf("writing report: %w", err)
		}
	}
	if diffJSON {
		return output.PrintJSON(result)
	}
	return nil
}

func runDiffGit(cmd *cobra.Command, args []string) error {
	cfg, wsDir, repoFilter, err := loadDiffWorkspace(cmd.Context())
	if err != nil {
		return err
	}
	if diffJSON || diffReport != "" {
		// --exit-code tells changed from unchanged even when arguments such as
		// --no-patch leave the output empty. --no-color overrides color.ui, and
		// comes first so that an explicit --color still wins.
		args = append([]string{"--no-color", "--exit-code"}, args...)
	}
	results := diff.GitDiff(cmd.Context(), cfg, wsDir, repoFilter, args, diffFromBase, diffJobs)
	if diffJSON || diffReport != "" {
		result := gitDiffResult(results)
		if err := writeDiffResult(result); err != nil {
			return err
		}
		return exitcode.FailedIf(cmd, result.Summary["failed"])
	}
	failed := 0
	for _, r := range results {
		output.PrintRepoHeader(r.Repo)
		fmt.Print(r.Stderr + r.Output)
		if r.Error != "" {
			failed++
			output.PrintWarning(fmt.Sprintf("%s: %s", r.Repo, r.Error))
		}
	}
	return exitcode.FailedIf(cmd, failed)
}

// gitDiffResult is the --json and --report output of git diff mode.
func gitDiffResult(results []diff.GitDiffResult) output.CommandResult {
	repos := make([]output.RepoResult, 0, len(results))
	changed, failed := 0, 0
	for _, r := range results {
		status := "unchanged"
		switch {
		case r.Error != "":
			status = output.StatusFailed
			failed++
		case r.Changed:
			status = "changed"
			changed++
		}
		repos = append(repos, output.RepoResult{Name: r.Repo, Status: status, Error: r.Error, DurationMS: output.Millis(r.Duration)})
	}
	return output.CommandResult{
		Command: "diff",
		Summary: map[string]int{"repos": len(results), "changed": changed, "failed": failed},
		Repos:   repos,
		Data:    map[string]any{"diffs": results},
	}
}

// fileRepoResults is the repos list of diff file: every scanned repository.
func fileRepoResults(timings []diff.RepoTiming) []output.RepoResult {
	repos := make([]output.RepoResult, 0, len(timings))
	for _, t := range timings {
		repos = append(repos, output.RepoResult{Name: t.Repo, Status: "ok", DurationMS: output.Millis(t.Duration)})
	}
	return repos
}

func runDiffFile(ctx context.Context, path string) error {
	cfg, wsDir, repoFilter, err := loadDiffWorkspace(ctx)
	if err != nil {
		return err
	}

	comparisons, timings, err := diff.CompareFile(ctx, cfg, wsDir, path, repoFilter, diffJobs)
	if err != nil {
		return fmt.Errorf("comparing files: %w", err)
	}

	result := output.CommandResult{
		Command: "diff file",
		Summary: map[string]int{"comparisons": len(comparisons)},
		Repos:   fileRepoResults(timings),
		Data:    map[string]any{"comparisons": comparisons},
	}

	if !diffJSON && diffReport == "" {
		for _, comp := range comparisons {
			fmt.Printf("\nComparing '%s' across repos:\n", comp.FileName)
			for i, rf := range comp.Repos {
				fmt.Printf("\n  [%s] %s\n", rf.Repo, rf.Path)
				if i > 0 {
					diffOut, err := diff.DiffFiles(ctx, comp.Repos[i-1], rf)
					if err != nil {
						output.PrintWarning(fmt.Sprintf("diff error: %v", err))
						continue
					}
					for _, line := range strings.Split(diffOut, "\n") {
						output.PrintDiffLine(line)
					}
				}
			}
		}
		if len(comparisons) == 0 {
			fmt.Printf("File '%s' not found in multiple repositories.\n", path)
		}
		return nil
	}

	return writeDiffResult(result)
}

func runDiffPattern(cmd *cobra.Command, pattern string) error {
	cfg, wsDir, repoFilter, err := loadDiffWorkspace(cmd.Context())
	if err != nil {
		return err
	}

	results, err := diff.SearchPattern(cmd.Context(), cfg, wsDir, pattern, repoFilter, diffJobs)
	if err != nil {
		return fmt.Errorf("searching pattern: %w", err)
	}

	total := 0
	failed := 0
	repos := make([]output.RepoResult, 0, len(results))
	// Keyed by repository for compatibility with earlier report consumers; the
	// human-readable listing below follows configuration order.
	occurrences := make(map[string][]diff.PatternOccurrence, len(results))
	for _, r := range results {
		total += len(r.Matches)
		if r.Error != "" {
			failed++
		}
		repos = append(repos, scanRepoResult(r.Repo, len(r.Matches), r.Error, "matched", r.Duration))
		occurrences[r.Repo] = r.Matches
	}

	result := output.CommandResult{
		Command: "diff pattern",
		Summary: map[string]int{"repos": len(results), "matches": total},
		Repos:   repos,
		Data:    map[string]any{"occurrences": occurrences},
	}

	if !diffJSON && diffReport == "" {
		for _, r := range results {
			output.PrintRepoHeader(r.Repo)
			if r.Error != "" {
				output.PrintWarning(fmt.Sprintf("searching %s: %s", r.Repo, r.Error))
				continue
			}
			if len(r.Matches) == 0 {
				fmt.Println("  (no matches)")
				continue
			}
			for _, m := range r.Matches {
				fmt.Printf("  %s:%d: %s\n", m.File, m.Line, strings.TrimSpace(m.Content))
			}
		}
	} else if err := writeDiffResult(result); err != nil {
		return err
	}

	return exitcode.FailedIf(cmd, failed)
}

func runDiffHistory(cmd *cobra.Command, query string) error {
	cfg, wsDir, repoFilter, err := loadDiffWorkspace(cmd.Context())
	if err != nil {
		return err
	}

	history, err := diff.SearchHistoryResults(cmd.Context(), cfg, wsDir, query, repoFilter, diffJobs)
	if err != nil {
		return err
	}

	repos := make([]output.RepoResult, 0, len(history))
	matches := 0
	failed := 0
	for _, h := range history {
		m := len(h.Lines)
		matches += m
		if h.Error != "" {
			failed++
		}
		repos = append(repos, scanRepoResult(h.Repo, m, h.Error, "ok", h.Duration))
	}

	if !diffJSON && diffReport == "" {
		for _, h := range history {
			output.PrintRepoHeader(h.Repo)
			switch {
			case h.Error != "":
				output.PrintWarning(fmt.Sprintf("%s: %s", h.Repo, h.Error))
			case len(h.Lines) == 0:
				fmt.Println("  (no matches)")
			default:
				fmt.Println(strings.Join(h.Lines, "\n"))
			}
		}
		return exitcode.FailedIf(cmd, failed)
	}

	result := output.CommandResult{
		Command: "diff history",
		Summary: map[string]int{"repos": len(history), "matches": matches},
		Repos:   repos,
		Data:    map[string]any{"history": history},
	}
	if err := writeDiffResult(result); err != nil {
		return err
	}
	return exitcode.FailedIf(cmd, failed)
}

func init() {
	rootCmd.AddCommand(diffCmd)

	registerDiffRepoFlag(diffCmd)
	registerDiffOutputFlags(diffCmd)
	diffCmd.Flags().BoolVar(&diffFromBase, "from-base", false, "show everything since the branch left its base, commits included")

	registerDiffRepoFlag(diffFileCmd)
	registerDiffOutputFlags(diffFileCmd)
	diffCmd.AddCommand(diffFileCmd)

	registerDiffRepoFlag(diffPatternCmd)
	registerDiffOutputFlags(diffPatternCmd)
	diffCmd.AddCommand(diffPatternCmd)

	registerDiffRepoFlag(diffHistoryCmd)
	registerDiffOutputFlags(diffHistoryCmd)
	diffCmd.AddCommand(diffHistoryCmd)
}
