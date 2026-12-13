package git

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"strings"

	"github.com/kohbis/xr/internal/telemetry"
)

func Run(ctx context.Context, dir string, args ...string) error {
	return RunOK(ctx, dir, nil, args...)
}

// RunOK is Run for a command that answers by exit status: an exit code in ok
// is an answer, not a failure, so a trace does not mark its span as an error.
// The error is still returned, for the caller to read the code from.
func RunOK(ctx context.Context, dir string, ok []int, args ...string) error {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	_, end := telemetry.StartProcess(ctx, cmd, ok...)
	err := cmd.Run()
	end(err)
	return err
}

func RunWithIO(ctx context.Context, dir string, stdout, stderr io.Writer, args ...string) error {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	_, end := telemetry.StartProcess(ctx, cmd)
	err := cmd.Run()
	end(err)
	return err
}

func RunOutput(ctx context.Context, dir string, args ...string) ([]byte, error) {
	return RunOutputOK(ctx, dir, nil, args...)
}

// RunOutputOK is RunOutput with exit codes that are answers; see RunOK.
func RunOutputOK(ctx context.Context, dir string, ok []int, args ...string) ([]byte, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	_, end := telemetry.StartProcess(ctx, cmd, ok...)
	out, err := cmd.Output()
	end(err)
	return out, err
}

func RunCombinedOutput(ctx context.Context, dir string, args ...string) ([]byte, error) {
	return RunCombinedOutputOK(ctx, dir, nil, args...)
}

// RunCombinedOutputOK is RunCombinedOutput with exit codes that are answers; see RunOK.
func RunCombinedOutputOK(ctx context.Context, dir string, ok []int, args ...string) ([]byte, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	_, end := telemetry.StartProcess(ctx, cmd, ok...)
	out, err := cmd.CombinedOutput()
	end(err)
	return out, err
}

func RunQuiet(ctx context.Context, dir string, args ...string) error {
	out, err := RunCombinedOutput(ctx, dir, args...)
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("%s", msg)
		}
		return err
	}
	return nil
}
