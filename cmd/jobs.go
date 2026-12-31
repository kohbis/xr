package cmd

import (
	"os"
	"strconv"

	"github.com/kohbis/xr/internal/parallel"
	"github.com/spf13/cobra"
)

// applyJobsDefault gives --jobs the value of XR_JOBS when the command has the
// flag and it was not passed. The value is set without marking the flag
// changed, so a command can still tell an explicit -j from the default: repo
// sync keeps prompting unless -j was given on the command line.
func applyJobsDefault(cmd *cobra.Command) error {
	f := cmd.Flags().Lookup("jobs")
	if f == nil || f.Changed {
		return nil
	}
	jobs, ok, err := parallel.JobsFromEnv(os.Getenv)
	if err != nil {
		// The command line is fine; its usage would not help.
		cmd.SilenceUsage = true
		return err
	}
	if !ok {
		return nil
	}
	return f.Value.Set(strconv.Itoa(jobs))
}
