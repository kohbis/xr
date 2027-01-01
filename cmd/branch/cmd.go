package branch

import (
	"github.com/kohbis/xr/internal/config"
	"github.com/kohbis/xr/internal/shellcomp"
	"github.com/spf13/cobra"
)

var Cmd = &cobra.Command{
	Use:     "branch",
	Short:   "List and clean up local branches across repositories",
	GroupID: "workspace",
	Long: `List and clean up the local branches of the repositories defined in
repos.yaml that no worktree has checked out.

'xr worktree list' and 'xr worktree prune' handle branches checked out in a
worktree. 'xr branch list' and 'xr branch prune' handle the rest: branches
with no worktree, left behind by worktrees removed without --delete-branch or
created outside xr.`,
}

func init() {
	Cmd.AddCommand(listCmd, pruneCmd)

	// A registration failure only means shell completion is unavailable, which
	// must not keep the command from running.
	for _, sub := range Cmd.Commands() {
		_ = sub.RegisterFlagCompletionFunc("repo", func(cmd *cobra.Command, _ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
			return shellcomp.RepoNameCandidates(config.CommandPath(cmd), nil, toComplete), cobra.ShellCompDirectiveNoFileComp
		})
		_ = sub.RegisterFlagCompletionFunc("tag", shellcomp.CompleteTags)
	}
}
