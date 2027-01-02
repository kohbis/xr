package branch

import (
	"fmt"
	"os"
	"text/tabwriter"

	"github.com/kohbis/xr/cmd/worktree"
	"github.com/kohbis/xr/internal/config"
	"github.com/kohbis/xr/internal/output"
	"github.com/kohbis/xr/internal/parallel"
	wt "github.com/kohbis/xr/internal/worktree"
	"github.com/spf13/cobra"
)

var (
	listRepos  []string
	listTags   []string
	listBranch string
	listPR     bool
	listJSON   bool
	listJobs   int
)

var listCmd = &cobra.Command{
	Use:   "list",
	Short: "List local branches that have no worktree",
	Long: `List the local branches of the repositories in repos.yaml that no worktree has
checked out: the branches 'xr branch prune' considers. Together with
'xr worktree list', which lists the branches that are checked out, it shows
every branch of a task, since a task is only a branch name shared across
repositories.

Left out, as in 'xr branch prune': a branch checked out in any worktree (the
main checkout included), the branch configured in repos.yaml, and the branch
origin/HEAD points to.

STATUS compares each branch with its upstream, with the markers of
'xr repo list': = level, > ahead, < behind, <> both. It is empty for a branch
with no upstream. UPSTREAM is the upstream branch, marked (gone) when it no
longer exists on origin, as after the branch was merged and deleted there. Both
reflect the last fetch, so run 'xr repo sync --update --prune' first.

--pr adds the latest pull request of each branch on GitHub, as in
'xr worktree list --pr'. It reads GitHub through the gh CLI, so it needs gh
installed and logged in, and fails when XR_NO_GH is set.

--jobs reads several repositories at once, and with --pr looks up several pull
requests at once. The output is the same.

Examples:
  xr branch list
  xr branch list -b 'feat-x*'
  xr branch list -t backend --json
  xr branch list -b 'feat-x*' --pr -j 8`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := parallel.ValidateJobs(listJobs); err != nil {
			return err
		}
		cfg, err := config.LoadCommand(cmd)
		if err != nil {
			return err
		}
		m := wt.New(cfg.Root(), cfg)
		m.Jobs = listJobs
		repos, err := m.SelectRepos(listRepos, listTags)
		if err != nil {
			return err
		}

		entries, err := m.Branches(cmd.Context(), repos, listBranch)
		if err != nil {
			return err
		}
		if listPR {
			if err := m.AttachPullRequests(cmd.Context(), entries); err != nil {
				return err
			}
		}

		if listJSON {
			// Marshal an empty listing as [] rather than null.
			if entries == nil {
				entries = []wt.Entry{}
			}
			return output.PrintJSON(output.CommandResult{
				Command: "branch list",
				Summary: map[string]int{"branches": len(entries)},
				Data:    map[string]any{"branches": entries},
			})
		}

		if len(entries) == 0 {
			fmt.Println("No branches without a worktree found.")
			return nil
		}

		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		header := "REPO\tBRANCH\tSTATUS\tUPSTREAM"
		if listPR {
			header += "\tPR"
		}
		if _, err := fmt.Fprintln(w, header); err != nil {
			return err
		}
		for _, e := range entries {
			line := fmt.Sprintf("%s\t%s\t%s\t%s", e.Repo, e.Branch, e.Status, upstreamColumn(e))
			if listPR {
				line += "\t" + worktree.PRColumn(e)
			}
			if _, err := fmt.Fprintln(w, line); err != nil {
				return err
			}
		}
		if err := w.Flush(); err != nil {
			return err
		}
		worktree.PrintPRWarnings(entries)
		return nil
	},
}

// upstreamColumn renders UPSTREAM: the upstream branch, "(gone)" after it when
// it was deleted, "-" when the branch has none.
func upstreamColumn(e wt.Entry) string {
	switch {
	case e.Upstream == "":
		return "-"
	case e.UpstreamGone:
		return e.Upstream + " (gone)"
	}
	return e.Upstream
}

func init() {
	listCmd.Flags().StringArrayVarP(&listRepos, "repo", "r", nil, "limit to a repository (repeatable)")
	listCmd.Flags().StringArrayVarP(&listTags, "tag", "t", nil, "limit to repos with any of these tags (repeatable)")
	listCmd.Flags().StringVarP(&listBranch, "branch", "b", "", "filter branches by glob pattern (e.g. 'feat-x*')")
	listCmd.Flags().BoolVar(&listPR, "pr", false, "show the latest pull request of each branch (uses gh)")
	listCmd.Flags().BoolVar(&listJSON, "json", false, "output in JSON format")
	listCmd.Flags().IntVarP(&listJobs, "jobs", "j", 1, "number of repositories, and pull requests with --pr, to read concurrently")
}
