package cmd

import (
	"context"
	"fmt"
	"os"

	"github.com/kohbis/xr/cmd/branch"
	"github.com/kohbis/xr/cmd/repo"
	"github.com/kohbis/xr/cmd/worktree"
	"github.com/kohbis/xr/internal/exitcode"
	"github.com/kohbis/xr/internal/git"
	"github.com/kohbis/xr/internal/output"
	"github.com/kohbis/xr/internal/shellcomp"
	"github.com/spf13/cobra"
)

var (
	cfgFile        string
	noColor        bool
	nonInteractive bool
	yes            bool
)

var rootCmd = &cobra.Command{
	Use:   "xr",
	Short: "Cross-repository search & management CLI",
	Long: `xr is a CLI tool for searching and managing multiple repositories.
Define repositories in repos.yaml and use xr to search, view, and compare across them.

Environment:
  XR_NO_GH   set to 1 to keep xr from running gh: the flags that read GitHub
             (worktree list --pr, worktree prune --pr-merged / --closed,
             branch prune --pr-merged / --closed, repo import --github) then
             fail, and nothing else changes`,
	PersistentPreRun: func(_ *cobra.Command, _ []string) {
		output.BeginCommand()
		output.SetColorEnabled(!noColor)
	},
}

func Execute() {
	if err := execute(); err != nil {
		// The command already reported the failure in its own output.
		if code, ok := exitcode.From(err); ok {
			os.Exit(code)
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func execute() error {
	// Before anything starts git or a child process, including completion.
	git.UnsetLocalEnv()
	// Every subcommand is registered by now: package init functions run before
	// main, and cobra adds its own completion command in InitDefaultCompletionCmd.
	shellcomp.OfferFlags(rootCmd)
	return rootCmd.ExecuteContext(context.Background())
}

// SetVersion sets rootCmd.Version for Cobra's --version / -v (see spf13/cobra Command.Version).
// Empty v defaults to "dev" (e.g. when main.version is unset at link time).
func SetVersion(v string) {
	if v == "" {
		v = "dev"
	}
	rootCmd.Version = v
}

func init() {
	rootCmd.PersistentFlags().StringVar(&cfgFile, "config", "", "config file (default: nearest repos.yaml in this or a parent directory)")
	rootCmd.PersistentFlags().BoolVar(&noColor, "no-color", false, "disable ANSI colors in output")
	rootCmd.PersistentFlags().BoolVar(&nonInteractive, "non-interactive", false, "disable prompts; fail instead of waiting for input")
	rootCmd.PersistentFlags().BoolVar(&yes, "yes", false, "confirm destructive or write actions without prompting")

	rootCmd.AddGroup(
		&cobra.Group{ID: "workspace", Title: "Workspace"},
		&cobra.Group{ID: "repo", Title: "Repository management"},
		&cobra.Group{ID: "cross", Title: "Cross-repository"},
		&cobra.Group{ID: "meta", Title: "Other"},
	)

	rootCmd.AddCommand(repo.Cmd)
	rootCmd.AddCommand(worktree.Cmd)
	rootCmd.AddCommand(branch.Cmd)

	// Ensure the default completion command is present so it can be grouped.
	rootCmd.InitDefaultCompletionCmd()
	if completionCmd, _, err := rootCmd.Find([]string{"completion"}); err == nil {
		completionCmd.GroupID = "meta"
	}
}
