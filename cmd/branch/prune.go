package branch

import (
	"fmt"

	"github.com/kohbis/xr/cmd/worktree"
	"github.com/kohbis/xr/internal/config"
	"github.com/kohbis/xr/internal/interactive"
	"github.com/kohbis/xr/internal/parallel"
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
	pruneJobs     int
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

--jobs works on several repositories at once. Within one repository the
--merged checks run concurrently too. Branch deletions and the pull request
head checks of --pr-merged and --closed, which may fetch, run one at a time
per repository, since they write to it. The confirmation is asked once, before
anything is deleted, and the output is the same at any value.

Examples:
  xr repo sync --update --prune
  xr branch prune --merged --pr-merged --closed --dry-run
  xr branch prune --merged --pr-merged --closed --yes
  xr branch prune --merged -b 'feat-x*' --yes
  xr branch prune --merged --pr-merged -j 8 --dry-run`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := parallel.ValidateJobs(pruneJobs); err != nil {
			return err
		}
		if !pruneMerged && !prunePRMerged && !pruneClosed {
			return fmt.Errorf("branch prune needs --merged, --pr-merged or --closed")
		}
		cfg, err := config.LoadCommand(cmd)
		if err != nil {
			return err
		}
		m := wt.New(cfg.Root(), cfg)
		m.Jobs = pruneJobs
		repos, err := m.SelectRepos(pruneRepos, pruneTags)
		if err != nil {
			return err
		}

		entries, err := m.Branches(cmd.Context(), repos, pruneBranch)
		if err != nil {
			return err
		}
		candidates, skipped, err := m.Finished(cmd.Context(), entries, wt.FinishOptions{Merged: pruneMerged, PRMerged: prunePRMerged, Closed: pruneClosed})
		if err != nil {
			return err
		}
		result := &wt.Result{Outcomes: skipped}

		if len(candidates) == 0 {
			if !pruneJSON {
				fmt.Println("No finished branches to delete.")
			}
			return worktree.ReportResult(cmd, "branch prune", result, pruneJSON)
		}
		if !pruneJSON {
			fmt.Printf("The following branch(es) are finished:\n")
			for _, c := range candidates {
				fmt.Printf("  - %-20s %-24s %s\n", c.Entry.Repo, c.Entry.Branch, c.Reason)
			}
		}
		if !pruneDryRun {
			confirmed, err := interactive.ConfirmOrYes(cmd, "branch prune", "Proceed")
			if err != nil {
				return err
			}
			if !confirmed {
				if pruneJSON {
					return worktree.ReportResult(cmd, "branch prune", result, pruneJSON)
				}
				fmt.Println("Aborted.")
				return nil
			}
		}
		finished := make([]wt.Entry, 0, len(candidates))
		for _, c := range candidates {
			finished = append(finished, c.Entry)
		}
		result.Outcomes = append(result.Outcomes, m.DeleteBranches(cmd.Context(), finished, pruneDryRun).Outcomes...)
		return worktree.ReportResult(cmd, "branch prune", result, pruneJSON)
	},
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
	pruneCmd.Flags().IntVarP(&pruneJobs, "jobs", "j", 1, "number of repositories, and checks, to run concurrently")
}
