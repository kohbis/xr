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
  OTEL_EXPORTER_OTLP_ENDPOINT
             set to export traces: xr records one span per command, per
             repository and per git / gh / diff / exec process. The other
             OTEL_* variables for traces are honored (OTEL_EXPORTER_OTLP_TRACES_ENDPOINT,
             _HEADERS, _TIMEOUT, OTEL_SERVICE_NAME, OTEL_RESOURCE_ATTRIBUTES,
             OTEL_SDK_DISABLED). A failed export prints one line to stderr and
             never changes the exit status
  OTEL_TRACES_EXPORTER
             any value but otlp turns tracing off; otlp makes xr warn when it
             cannot export (unset: silent)
  OTEL_EXPORTER_OTLP_PROTOCOL
             only OTLP over http is supported (http/json, http/protobuf, both
             sent as JSON); grpc exports nothing
  XR_OTEL_*  every OTEL_* variable above can be set with this prefix. If any
             XR_OTEL_* variable is set, xr reads only XR_OTEL_* and ignores
             OTEL_*. Use it where OTEL_* does not reach xr (Claude Code does
             not pass OTEL_* to Bash commands): put
             XR_OTEL_EXPORTER_OTLP_ENDPOINT in settings.json env
  TRACEPARENT
             joins xr's spans to the caller's trace, and xr exec passes the
             span of the command it runs to that command
  XR_OTEL_LOG_DETAILS
             set to 1 to record each process's full command line
  XR_JOBS    default for --jobs on the commands that have it (repo list,
             repo sync, exec, search, diff, worktree list / prune, branch
             list / prune). -j on the command line wins. Output is the same at
             any value. repo sync still prompts, one repository at a time,
             unless -j is passed or the run cannot prompt (--non-interactive,
             --json, no terminal)
  XR_NO_GH   set to 1 to keep xr from running gh: the flags that read GitHub
             (worktree list --pr, worktree prune --pr-merged / --closed,
             branch prune --pr-merged / --closed, repo import --github) then
             fail, and nothing else changes`,
	PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
		output.BeginCommand()
		output.SetColorEnabled(!noColor)
		// Before the trace, so its xr.jobs attribute is the count that runs.
		if err := applyJobsDefault(cmd); err != nil {
			return err
		}
		startTrace(cmd)
		return nil
	},
}

func Execute() {
	code := 0
	if err := execute(); err != nil {
		code = 1
		// The command already reported the failure in its own output.
		if c, ok := exitcode.From(err); ok {
			code = c
		} else {
			fmt.Fprintln(os.Stderr, err)
		}
	}
	// Export before exiting: os.Exit would drop the unsent spans.
	finishTrace(code)
	os.Exit(code)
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
