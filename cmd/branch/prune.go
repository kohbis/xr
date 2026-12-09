package branch

import (
	"fmt"
	"os"

	"github.com/kohbis/xr/internal/config"
	"github.com/kohbis/xr/internal/exitcode"
	"github.com/kohbis/xr/internal/interactive"
	"github.com/kohbis/xr/internal/output"
	wt "github.com/kohbis/xr/internal/worktree"
	"github.com/spf13/cobra"
)

var (
	pruneRepos    []string
	pruneTags     []string
	pruneBranch   string
	pruneMerged   bool
	prunePRMerged bool
	pruneClosed   bool
	pruneDryRun   bool
	pruneJSON     bool
)

var pruneCmd = &cobra.Command{
	Use:   "prune",
	Short: "Delete finished local branches that have no worktree",
	Long: `Delete the local branches that no worktree has checked out and that are
finished, judged as 'xr worktree prune' judges worktrees. Give at least one of:

  --merged     the branch landed in the repository's default branch on origin
               (origin/<branch> from repos.yaml, or origin/HEAD), by a merge
               commit or a squash or rebase merge
  --pr-merged  the branch's latest pull request on GitHub was merged
  --closed     the branch's latest pull request was closed without merging

Always kept: a branch checked out in any worktree (the main checkout
included), the branch configured in repos.yaml, the branch origin/HEAD points
to, and a branch with commits that are not in the default branch or the pull
request's head. A branch that moves after the check is kept and reported
failed.

git cannot tell a long-lived branch from a finished one. A branch such as
develop that was merged into the default branch with a merge commit counts as
merged and is deleted. All of its commits are in the default branch, and
origin keeps its own copy. To consider only task branches, pass -b, for
example -b 'feat/*'.

--merged reflects the last fetch, so run 'xr repo sync --update --prune'
first. --pr-merged and --closed read GitHub through the gh CLI, so they need
gh installed and logged in, and fail when XR_NO_GH is set; a repository whose
origin is not on GitHub is skipped.

Deleting requires confirmation or --yes. With -b, only branches matching the
glob are considered.

Examples:
  xr repo sync --update --prune
  xr branch prune --merged --pr-merged --closed --dry-run
  xr branch prune --merged --pr-merged --closed --yes
  xr branch prune --merged -b 'feat-x*' --yes`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if !pruneMerged && !prunePRMerged && !pruneClosed {
			return fmt.Errorf("branch prune needs --merged, --pr-merged or --closed")
		}
		cfg, err := config.LoadCommand(cmd)
		if err != nil {
			return err
		}
		m := wt.New(cfg.Root(), cfg)
		repos, err := selectRepos(m, pruneRepos, pruneTags)
		if err != nil {
			return err
		}

		entries, err := m.Branches(repos, pruneBranch)
		if err != nil {
			return err
		}
		candidates, skipped, err := m.Finished(entries, wt.FinishOptions{Merged: pruneMerged, PRMerged: prunePRMerged, Closed: pruneClosed})
		if err != nil {
			return err
		}
		result := &wt.Result{Outcomes: skipped}

		if len(candidates) == 0 {
			if !pruneJSON {
				fmt.Println("No finished branches to delete.")
			}
			return report(cmd, result)
		}
		if !pruneJSON {
			fmt.Printf("The following branch(es) are finished:\n")
			for _, c := range candidates {
				fmt.Printf("  - %-20s %-24s %s\n", c.Entry.Repo, c.Entry.Branch, c.Reason)
			}
		}
		if !pruneDryRun {
			confirmed, err := confirmDelete(cmd)
			if err != nil {
				return err
			}
			if !confirmed {
				if pruneJSON {
					return report(cmd, result)
				}
				fmt.Println("Aborted.")
				return nil
			}
		}
		finished := make([]wt.Entry, 0, len(candidates))
		for _, c := range candidates {
			finished = append(finished, c.Entry)
		}
		result.Outcomes = append(result.Outcomes, m.DeleteBranches(finished, pruneDryRun).Outcomes...)
		return report(cmd, result)
	},
}

// selectRepos applies --repo and --tag: a repository must match both, as in
// 'xr worktree'.
func selectRepos(m *wt.Manager, names, tags []string) ([]config.Repository, error) {
	repos, err := m.SelectRepos(names)
	if err != nil || len(tags) == 0 {
		return repos, err
	}
	tagged := make(map[string]bool)
	for _, r := range m.Config.WithTags(tags).Repositories {
		tagged[r.Name] = true
	}
	selected := make([]config.Repository, 0, len(repos))
	for _, r := range repos {
		if tagged[r.Name] {
			selected = append(selected, r)
		}
	}
	return selected, nil
}

func confirmDelete(cmd *cobra.Command) (bool, error) {
	if interactive.Yes(cmd) {
		return true, nil
	}
	shouldPrompt, err := interactive.ShouldPrompt(cmd)
	if err != nil {
		return false, err
	}
	if !shouldPrompt {
		return false, fmt.Errorf("non-interactive branch prune requires --yes")
	}
	return interactive.Confirm("Proceed", true)
}

// report prints the result as text or JSON, and exits non-zero when any
// branch failed, so the exit status alone can gate a pipeline.
func report(cmd *cobra.Command, result *wt.Result) error {
	changed, skipped, failed := result.Counts()
	if pruneJSON {
		outcomes := result.Outcomes
		if outcomes == nil {
			outcomes = []wt.Outcome{}
		}
		summaries := result.ByRepo()
		repos := make([]output.RepoResult, 0, len(summaries))
		for _, s := range summaries {
			repos = append(repos, output.RepoResult{Name: s.Repo, Status: s.Status, Error: s.Error, Metrics: s.Counts})
		}
		err := output.PrintJSON(output.CommandResult{
			Command: "branch prune",
			Summary: map[string]int{"changed": changed, "skipped": skipped, "failed": failed},
			Repos:   repos,
			Data:    map[string]any{"outcomes": outcomes},
		})
		if err != nil {
			return err
		}
	} else {
		p := output.NewSyncPrinter(os.Stdout, os.Stderr)
		for _, o := range result.Outcomes {
			p.Header(o.Repo, "branch")
			switch o.Status {
			case wt.StatusDeleted:
				p.OK("deleted branch " + o.Branch)
			case wt.StatusPreview:
				p.Skip("preview: " + o.Detail)
			case wt.StatusSkipped:
				p.Skip(o.Detail)
			case wt.StatusFailed:
				p.Fail(o.Detail)
			}
		}
		output.PrintActionSummary("deleted", changed, skipped, failed)
	}
	return exitcode.FailedIf(cmd, failed)
}

func init() {
	pruneCmd.Flags().StringArrayVarP(&pruneRepos, "repo", "r", nil, "limit to a repository (repeatable)")
	pruneCmd.Flags().StringArrayVarP(&pruneTags, "tag", "t", nil, "limit to repos with any of these tags (repeatable)")
	pruneCmd.Flags().StringVarP(&pruneBranch, "branch", "b", "", "only consider branches matching a glob pattern (e.g. 'feat-x*')")
	pruneCmd.Flags().BoolVar(&pruneMerged, "merged", false, "delete branches merged into origin's default branch")
	pruneCmd.Flags().BoolVar(&prunePRMerged, "pr-merged", false, "delete branches whose pull request was merged on GitHub (uses gh)")
	pruneCmd.Flags().BoolVar(&pruneClosed, "closed", false, "delete branches whose pull request was closed without merging (uses gh)")
	pruneCmd.Flags().BoolVar(&pruneDryRun, "dry-run", false, "preview only, delete nothing")
	pruneCmd.Flags().BoolVar(&pruneJSON, "json", false, "output in JSON format")
}
