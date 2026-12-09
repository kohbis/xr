package branch

import (
	"github.com/kohbis/xr/internal/config"
	"github.com/kohbis/xr/internal/shellcomp"
	"github.com/spf13/cobra"
)

var Cmd = &cobra.Command{
	Use:     "branch",
	Short:   "Clean up local branches across repositories",
	GroupID: "workspace",
	Long: `Clean up the local branches of the repositories defined in repos.yaml.

'xr worktree prune' handles branches checked out in a worktree. 'xr branch
prune' handles the rest: finished branches with no worktree, left behind by
worktrees removed without --delete-branch or created outside xr.`,
}

func init() {
	Cmd.AddCommand(pruneCmd)

	// A registration failure only means shell completion is unavailable, which
	// must not keep the command from running.
	for _, sub := range Cmd.Commands() {
		_ = sub.RegisterFlagCompletionFunc("repo", func(cmd *cobra.Command, _ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
			return shellcomp.RepoNameCandidates(config.CommandPath(cmd), nil, toComplete), cobra.ShellCompDirectiveNoFileComp
		})
		_ = sub.RegisterFlagCompletionFunc("tag", shellcomp.CompleteTags)
	}
}
