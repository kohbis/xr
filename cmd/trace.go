package cmd

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/kohbis/xr/internal/telemetry"
	"github.com/spf13/cobra"
)

// The command's trace. Both stay nil unless OTEL_* variables turn tracing on,
// and every telemetry function accepts nil.
var (
	tracer   *telemetry.Tracer
	rootSpan *telemetry.Span
)

// startTrace opens the root span of the command about to run and hands it to
// the command through its context. Shell completion never exports.
func startTrace(cmd *cobra.Command) {
	if strings.HasPrefix(cmd.Name(), cobra.ShellCompRequestCmd) {
		return
	}
	cfg, enabled, warning := telemetry.ConfigFromEnv(os.Getenv, cmd.Root().Version)
	if warning != "" {
		fmt.Fprintln(os.Stderr, warning)
	}
	if !enabled {
		return
	}
	ctx, t := telemetry.Setup(cmd.Context(), cfg)
	if t == nil {
		return // the caller's trace is not sampled
	}
	attrs := []telemetry.Attr{telemetry.String("xr.command", strings.TrimPrefix(cmd.CommandPath(), cmd.Root().Name()+" "))}
	if f := cmd.Flags().Lookup("jobs"); f != nil {
		if jobs, err := cmd.Flags().GetInt("jobs"); err == nil {
			attrs = append(attrs, telemetry.Int("xr.jobs", int64(jobs)))
		}
	}
	ctx, rootSpan = telemetry.Start(ctx, cmd.CommandPath(), attrs...)
	tracer = t
	cmd.SetContext(ctx)
}

// finishTrace ends the root span with the process exit code and exports the
// trace. A failed export is one line on stderr: it never changes the exit
// status and never reaches stdout.
func finishTrace(code int) {
	if tracer == nil {
		return
	}
	var err error
	if code != 0 {
		err = fmt.Errorf("exit status %d", code)
	}
	rootSpan.SetAttributes(telemetry.Int("process.exit.code", int64(code)))
	rootSpan.End(err)
	if err := tracer.Shutdown(context.Background()); err != nil {
		fmt.Fprintf(os.Stderr, "xr: exporting traces: %v\n", err)
	}
}
