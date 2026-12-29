package worktree

import (
	"os"
	"strings"

	"github.com/kohbis/xr/internal/exitcode"
	"github.com/kohbis/xr/internal/output"
	wt "github.com/kohbis/xr/internal/worktree"
	"github.com/spf13/cobra"
)

func printOutcomes(kind string, result *wt.Result) {
	p := output.NewSyncPrinter(os.Stdout, os.Stderr)
	for _, o := range result.Outcomes {
		p.Header(o.Repo, kind)
		switch o.Status {
		case wt.StatusCreated:
			if o.Detail != "" {
				p.Action(o.Detail)
			}
			p.OK(displayPath(o.Path))
		case wt.StatusRemoved:
			msg := "removed " + displayPath(o.Path)
			if o.BranchDeleted {
				msg += ", deleted branch " + o.Branch
			}
			p.OK(msg)
		case wt.StatusDeleted:
			p.OK("deleted branch " + o.Branch)
		case wt.StatusPruned:
			msg := "pruned stale worktree entries"
			if o.Detail != "" {
				msg += ": " + o.Detail
			}
			p.OK(msg)
		case wt.StatusPreview:
			msg := "preview"
			if o.Detail != "" {
				msg += ": " + o.Detail
			}
			if o.Path != "" {
				msg += " → " + displayPath(o.Path)
			}
			p.Skip(msg)
		case wt.StatusSkipped:
			p.Skip(o.Detail)
		case wt.StatusFailed:
			p.Fail(o.Detail)
		}
	}
}

func jsonResult(command string, result *wt.Result) output.CommandResult {
	changed, skipped, failed := result.Counts()
	// Marshal an empty result as [] rather than null, so consumers can iterate
	// without a nil check.
	outcomes := result.Outcomes
	if outcomes == nil {
		outcomes = []wt.Outcome{}
	}
	summaries := result.ByRepo()
	repos := make([]output.RepoResult, 0, len(summaries))
	for _, s := range summaries {
		repos = append(repos, output.RepoResult{Name: s.Repo, Status: s.Status, Error: s.Error, Metrics: s.Counts, DurationMS: output.MillisOf(s.Duration)})
	}
	return output.CommandResult{
		Command: command,
		Summary: map[string]int{
			"changed": changed,
			"skipped": skipped,
			"failed":  failed,
		},
		Repos: repos,
		Data:  map[string]any{"outcomes": outcomes},
	}
}

// ReportResult prints a result in the requested format. Per-repository
// failures are reported in the output rather than as a command error, matching
// 'xr repo sync', and like it the command then exits non-zero so the exit
// status alone can gate a pipeline. command is the full command name, such as
// "worktree prune"; 'xr branch prune' reports through it too.
func ReportResult(cmd *cobra.Command, command string, result *wt.Result, asJSON bool) error {
	changed, skipped, failed := result.Counts()
	if asJSON {
		if err := output.PrintJSON(jsonResult(command, result)); err != nil {
			return err
		}
	} else {
		kind, _, _ := strings.Cut(command, " ")
		printOutcomes(kind, result)
		output.PrintActionSummary(changedLabel(command), changed, skipped, failed)
	}
	return exitcode.FailedIf(cmd, failed)
}

func changedLabel(command string) string {
	switch command {
	case "worktree add":
		return "created"
	case "worktree remove":
		return "removed"
	case "worktree prune":
		return "pruned"
	case "branch prune":
		return "deleted"
	default:
		return "done"
	}
}
