// Package runner executes one command in each workspace repository.
//
// The command is run directly, without a shell, so arguments reach it exactly
// as given. Pipelines and globbing need an explicit shell (for example
// `bash -c "..."`).
package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/kohbis/xr/internal/config"
	"github.com/kohbis/xr/internal/git"
	"github.com/kohbis/xr/internal/output"
	"github.com/kohbis/xr/internal/parallel"
	"github.com/kohbis/xr/internal/telemetry"
)

// Options configures Run.
type Options struct {
	// RepoFilter limits execution to the named repositories. Empty runs in all.
	RepoFilter []string

	// Jobs is the number of repositories running concurrently. Values below 2
	// run sequentially and stream each command's output live. Above that, output
	// is buffered per repository and flushed in configuration order, so the
	// result reads the same but appears in bursts.
	Jobs int

	// Quiet suppresses human-readable output. Each repository's output is
	// captured into its RepoRun instead, for callers rendering JSON.
	Quiet bool

	// FailFast stops starting the command once it has failed in one repository.
	// Repositories that have already started are left to finish.
	FailFast bool
}

// RepoRun is the outcome of running the command in one repository.
type RepoRun struct {
	Name     string `json:"name"`
	Path     string `json:"path"`
	ExitCode int    `json:"exit_code"`
	Stdout   string `json:"stdout,omitempty"`
	Stderr   string `json:"stderr,omitempty"`
	Error    string `json:"error,omitempty"`

	// Missing reports that the repository is absent from the workspace, in which
	// case the command was not run.
	Missing bool `json:"missing,omitempty"`

	// Cancelled reports that the command was not started because an earlier
	// repository failed and FailFast is set.
	Cancelled bool `json:"cancelled,omitempty"`

	// Duration is the wall time the command ran in this repository. It is nil
	// for a repository that did not run, and is reported as duration_ms on the
	// repository's entry rather than in data.
	Duration *time.Duration `json:"-"`
}

// Status is the repository's status in --json output: ok, skipped (missing),
// cancelled or failed.
func (r RepoRun) Status() string {
	switch {
	case r.Missing:
		return "skipped"
	case r.Cancelled:
		return "cancelled"
	case r.Failed():
		return "failed"
	}
	return "ok"
}

// err describes a failed run for tracing, and is nil for any other.
func (r RepoRun) err() error {
	switch {
	case !r.Failed():
		return nil
	case r.Error != "":
		return errors.New(r.Error)
	}
	return fmt.Errorf("exit status %d", r.ExitCode)
}

// Failed reports whether the command ran and did not succeed. A missing or
// cancelled repository did not run, so it is not a failure.
func (r RepoRun) Failed() bool {
	return !r.Missing && !r.Cancelled && (r.ExitCode != 0 || r.Error != "")
}

// Result aggregates the outcome across repositories.
type Result struct {
	Runs      []RepoRun
	Ran       int
	Failed    int
	Missing   int
	Cancelled int
}

// Run executes args in each configured repository under wsDir.
func Run(ctx context.Context, cfg *config.Config, wsDir string, args []string, opts Options) (*Result, error) {
	if len(args) == 0 {
		return nil, errors.New("no command given")
	}

	targets := cfg.Select(opts.RepoFilter)

	runs := make([]RepoRun, len(targets))
	var stop atomic.Bool
	parallel.Run(len(targets), opts.Jobs, os.Stdout, os.Stderr,
		func(i int, out, errW io.Writer) {
			if opts.FailFast && stop.Load() {
				runs[i] = cancelledRun(targets[i], opts, out)
				return
			}
			rctx, span := telemetry.StartRepo(ctx, targets[i].Name)
			runs[i] = runRepo(rctx, targets[i], wsDir, args, opts, out, errW)
			span.EndRepo(runs[i].Status(), runs[i].err())
			if opts.FailFast && runs[i].Failed() {
				stop.Store(true)
			}
		})

	result := &Result{Runs: runs}
	for _, r := range runs {
		switch {
		case r.Missing:
			result.Missing++
		case r.Cancelled:
			result.Cancelled++
		case r.Failed():
			result.Failed++
		default:
			result.Ran++
		}
	}
	return result, nil
}

// cancelledRun records a repository that was not started because fail-fast
// already tripped. Its output matches the missing-repository skip line.
func cancelledRun(repo config.Repository, opts Options, stdout io.Writer) RepoRun {
	run := RepoRun{Name: repo.Name, Path: repo.Path, Cancelled: true}
	if !opts.Quiet {
		printHeader(stdout, repo.Name)
		_, _ = fmt.Fprintf(stdout, "%s\n", warn("skipped: not run after an earlier failure (--fail-fast)"))
	}
	return run
}

// runRepo runs the command in one repository, writing human-readable progress
// and the command's own output to stdout and stderr.
func runRepo(ctx context.Context, repo config.Repository, wsDir string, args []string, opts Options, stdout, stderr io.Writer) RepoRun {
	dir := filepath.Join(wsDir, repo.Path)
	run := RepoRun{Name: repo.Name, Path: repo.Path}

	if _, err := os.Stat(dir); err != nil {
		run.Missing = true
		run.Error = fmt.Sprintf("missing in workspace: %s", dir)
		if !opts.Quiet {
			printHeader(stdout, repo.Name)
			_, _ = fmt.Fprintf(stdout, "%s\n", warn("skipped: missing in workspace (run 'xr repo sync --clone-missing')"))
		}
		return run
	}

	var outBuf, errBuf bytes.Buffer
	cmdOut, cmdErr := stdout, stderr
	if opts.Quiet {
		cmdOut, cmdErr = &outBuf, &errBuf
	} else {
		printHeader(stdout, repo.Name)
	}

	// The base is offered, not required: a command that does not read it must
	// still run where it cannot be resolved, such as outside a git repository.
	// It is then set to empty, which also hides the value of an outer xr exec.
	base, err := git.DefaultBase(ctx, dir, repo.Branch)
	if err != nil {
		base = ""
	}

	c := exec.Command(args[0], args[1:]...)
	c.Dir = dir
	c.Stdout = cmdOut
	c.Stderr = cmdErr
	c.Env = append(os.Environ(),
		"XR_REPO_NAME="+repo.Name,
		"XR_REPO_PATH="+dir,
		"XR_REPO_BASE="+base,
	)
	// The command's own spans nest under its process span.
	pctx, end := telemetry.StartProcess(ctx, c)
	c.Env = append(c.Env, telemetry.Environ(pctx)...)
	start := time.Now()
	err = c.Run()
	took := time.Since(start)
	run.Duration = &took
	end(err)
	if opts.Quiet {
		run.Stdout = outBuf.String()
		run.Stderr = errBuf.String()
	}

	var exitErr *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &exitErr):
		run.ExitCode = exitErr.ExitCode()
	default:
		// The command could not be started at all (not found, not executable).
		run.ExitCode = -1
		run.Error = err.Error()
	}

	if !opts.Quiet && run.Failed() {
		msg := fmt.Sprintf("exit status %d", run.ExitCode)
		if run.Error != "" {
			msg = run.Error
		}
		_, _ = fmt.Fprintf(stdout, "%s\n", fail(msg))
	}
	return run
}

func printHeader(w io.Writer, name string) {
	_, _ = fmt.Fprint(w, output.RepoHeader(name))
}

func warn(msg string) string {
	return output.Dim("  " + msg)
}

func fail(msg string) string {
	return output.Red("  ✗ " + msg)
}
