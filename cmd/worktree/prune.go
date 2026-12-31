package worktree

import (
	"fmt"

	"github.com/kohbis/xr/internal/interactive"
	"github.com/kohbis/xr/internal/parallel"
	wt "github.com/kohbis/xr/internal/worktree"
	"github.com/spf13/cobra"
)

var (
	pruneRepos        []string
	pruneTags         []string
	pruneBranch       string
	pruneMerged       bool
	prunePRMerged     bool
	pruneClosed       bool
	pruneDryRun       bool
	pruneJSON         bool
	pruneDeleteBranch bool
	pruneJobs         int
)

var pruneCmd = &cobra.Command{
	Use:   "prune",
	Short: "Drop stale worktree entries and finished worktrees",
	Long: `Run 'git worktree prune' in each repository, dropping the administrative
entries of worktrees whose directory has been deleted outside of git.

With --merged, worktrees whose branch has been merged into the repository's
default branch on origin are removed as well: origin/<branch> from repos.yaml,
or origin/HEAD when no branch is set. Merge commits and squash or rebase merges
are recognized. A branch with commits that did not land, or with no commits of
its own yet, is kept. A branch fast-forwarded into the default branch, or
squashed with further edits made while merging, is not recognized and is kept;
remove it with 'xr worktree remove'. This check reflects the last fetch, so run
'xr repo sync --update --prune' first.

git cannot tell a long-lived branch from a finished one. A worktree of a
branch such as develop that was merged into the default branch with a merge
commit counts as merged and is removed. To consider only task branches, pass
-b, for example -b 'feat/*'.

With --pr-merged, worktrees whose branch's latest pull request on GitHub was
merged are removed as well. It catches what --merged cannot: a squash-merged
pull request whose head is ahead of the local branch (review commits pushed
from elsewhere) and gone from origin, so git alone has nothing to compare.

With --closed, worktrees whose branch's latest pull request on GitHub was
closed without merging are removed as well.

--pr-merged and --closed keep a branch with commits that are not in the pull
request's head, fetching a head missing locally from origin; a head that
cannot be fetched keeps the worktree and is reported. They read GitHub through
the gh CLI, so they need gh installed and logged in, and fail when XR_NO_GH is
set; a repository whose origin is not on GitHub is skipped.

Removal requires confirmation or --yes and stops at worktrees with uncommitted
changes. The local branch is kept unless --delete-branch is given; even then, a
branch with commits made after the check is kept.

With -b, --merged, --pr-merged and --closed consider only worktrees whose
branch matches the glob, so cleaning up one task leaves the finished worktrees
of other tasks in place. -b and --delete-branch need --merged, --pr-merged or
--closed.

--jobs works on several repositories at once: listing, judging, removing and
'git worktree prune'. Within one repository the --merged checks run
concurrently too. Removals, branch deletions and the pull request head checks
of --pr-merged and --closed, which may fetch, run one at a time per
repository, since they write to it. The confirmation is asked once, before
anything is removed, and the output is the same at any value.

Examples:
  xr worktree prune
  xr repo sync --update --prune && xr worktree prune --merged
  xr worktree prune --merged --pr-merged --closed --dry-run
  xr worktree prune --merged --pr-merged --closed -b 'feat-x*' --yes
  xr worktree prune --merged --closed --delete-branch --yes
  xr worktree prune --merged --pr-merged -j 8 --dry-run`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := parallel.ValidateJobs(pruneJobs); err != nil {
			return err
		}
		// Plain 'git worktree prune' is per repository, so -b alone would
		// silently scope nothing.
		removesFinished := pruneMerged || prunePRMerged || pruneClosed
		if pruneBranch != "" && !removesFinished {
			return fmt.Errorf("--branch needs --merged, --pr-merged or --closed")
		}
		if pruneDeleteBranch && !removesFinished {
			return fmt.Errorf("--delete-branch needs --merged, --pr-merged or --closed")
		}
		m, err := newManager(cmd)
		if err != nil {
			return err
		}
		m.Jobs = pruneJobs
		repos, err := m.SelectRepos(pruneRepos, pruneTags)
		if err != nil {
			return err
		}

		combined := &wt.Result{}

		if removesFinished {
			entries, err := m.List(cmd.Context(), repos, pruneBranch)
			if err != nil {
				return err
			}
			candidates, skipped, err := m.Finished(cmd.Context(), entries, wt.FinishOptions{Merged: pruneMerged, PRMerged: prunePRMerged, Closed: pruneClosed})
			if err != nil {
				return err
			}
			combined.Outcomes = append(combined.Outcomes, skipped...)

			if len(candidates) == 0 && !pruneJSON {
				fmt.Println("No finished worktrees to remove.")
			}
			if len(candidates) > 0 {
				if !pruneJSON {
					if pruneDeleteBranch {
						fmt.Printf("The following worktree(s) are finished; their local branches will be deleted too:\n")
					} else {
						fmt.Printf("The following worktree(s) are finished:\n")
					}
					for _, c := range candidates {
						fmt.Printf("  - %-20s %-24s %-8s %s\n", c.Entry.Repo, c.Entry.Branch, c.Reason, displayPath(c.Entry.Path))
					}
				}
				if !pruneDryRun {
					confirmed, err := interactive.ConfirmOrYes(cmd, "remove", "Proceed")
					if err != nil {
						return err
					}
					if !confirmed {
						if pruneJSON {
							return ReportResult(cmd, "worktree prune", combined, true)
						}
						fmt.Println("Aborted.")
						return nil
					}
				}
				finished := make([]wt.Entry, 0, len(candidates))
				for _, c := range candidates {
					finished = append(finished, c.Entry)
				}
				result := m.Remove(cmd.Context(), finished, wt.RemoveOptions{DryRun: pruneDryRun, DeleteBranch: pruneDeleteBranch})
				combined.Outcomes = append(combined.Outcomes, result.Outcomes...)
			}
		}

		result := m.Prune(cmd.Context(), repos, pruneDryRun)
		combined.Outcomes = append(combined.Outcomes, result.Outcomes...)

		return ReportResult(cmd, "worktree prune", combined, pruneJSON)
	},
}

func init() {
	pruneCmd.Flags().StringArrayVarP(&pruneRepos, "repo", "r", nil, "limit to a repository (repeatable)")
	pruneCmd.Flags().StringArrayVarP(&pruneTags, "tag", "t", nil, "limit to repos with any of these tags (repeatable)")
	pruneCmd.Flags().StringVarP(&pruneBranch, "branch", "b", "", "filter --merged, --pr-merged and --closed by branch glob pattern (e.g. 'feat-x*')")
	pruneCmd.Flags().BoolVar(&pruneMerged, "merged", false, "also remove worktrees whose branch is merged into origin's default branch")
	pruneCmd.Flags().BoolVar(&prunePRMerged, "pr-merged", false, "also remove worktrees whose pull request was merged on GitHub (uses gh)")
	pruneCmd.Flags().BoolVar(&pruneClosed, "closed", false, "also remove worktrees whose pull request was closed without merging (uses gh)")
	pruneCmd.Flags().BoolVar(&pruneDeleteBranch, "delete-branch", false, "also delete the local branch of each removed worktree")
	pruneCmd.Flags().BoolVar(&pruneDryRun, "dry-run", false, "preview only, remove nothing")
	pruneCmd.Flags().BoolVar(&pruneJSON, "json", false, "output in JSON format")
	pruneCmd.Flags().IntVarP(&pruneJobs, "jobs", "j", 1, "number of repositories, and checks, to run concurrently")
}
