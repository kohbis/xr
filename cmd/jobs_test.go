package cmd

import (
	"context"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// Pins the wiring, not the rule: internal/parallel tests ValidateJobs itself.
// exec had no check at all until it was routed through it.
func TestJobsFlagRejectedBelowOne(t *testing.T) {
	tests := []struct {
		name string
		set  func(int)
		run  func() error
	}{
		{
			name: "exec",
			set:  func(n int) { execJobs = n },
			run:  func() error { execCmd.SetContext(context.Background()); return execCmd.RunE(execCmd, []string{"true"}) },
		},
		{
			name: "search",
			set:  func(n int) { searchJobs = n },
			run: func() error {
				searchCmd.SetContext(context.Background())
				return searchCmd.RunE(searchCmd, []string{"pattern"})
			},
		},
		{
			name: "diff",
			set:  func(n int) { diffJobs = n },
			run:  func() error { _, _, _, err := loadDiffWorkspace(t.Context()); return err },
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Cleanup(func() { tt.set(1) })

			tt.set(0)
			err := tt.run()
			if err == nil || !strings.Contains(err.Error(), "--jobs must be at least 1") {
				t.Fatalf("with --jobs 0: error = %v, want it to mention --jobs must be at least 1", err)
			}

			// A valid value gets past the check; the command then fails for its
			// own reasons, which is not what is under test.
			tt.set(2)
			if err := tt.run(); err != nil && strings.Contains(err.Error(), "--jobs") {
				t.Errorf("with --jobs 2: error = %v, want the jobs check to pass", err)
			}
		})
	}
}

func TestApplyJobsDefault(t *testing.T) {
	newCmd := func(args ...string) (*cobra.Command, *int) {
		t.Helper()
		var jobs int
		c := &cobra.Command{Use: "x"}
		c.Flags().IntVarP(&jobs, "jobs", "j", 1, "")
		if err := c.Flags().Parse(args); err != nil {
			t.Fatalf("parse %v: %v", args, err)
		}
		return c, &jobs
	}

	t.Run("XR_JOBS sets the default without marking the flag changed", func(t *testing.T) {
		t.Setenv("XR_JOBS", "6")
		c, jobs := newCmd()
		if err := applyJobsDefault(c); err != nil {
			t.Fatalf("applyJobsDefault() error = %v", err)
		}
		if *jobs != 6 {
			t.Fatalf("jobs = %d, want 6", *jobs)
		}
		if c.Flags().Changed("jobs") {
			t.Fatal("jobs is marked changed; repo sync would then stop prompting")
		}
	})

	t.Run("-j on the command line wins", func(t *testing.T) {
		t.Setenv("XR_JOBS", "6")
		c, jobs := newCmd("-j", "3")
		if err := applyJobsDefault(c); err != nil {
			t.Fatalf("applyJobsDefault() error = %v", err)
		}
		if *jobs != 3 {
			t.Fatalf("jobs = %d, want 3", *jobs)
		}
	})

	t.Run("unset keeps the flag default", func(t *testing.T) {
		t.Setenv("XR_JOBS", "")
		c, jobs := newCmd()
		if err := applyJobsDefault(c); err != nil || *jobs != 1 {
			t.Fatalf("applyJobsDefault() = %v, jobs = %d; want nil, 1", err, *jobs)
		}
	})

	t.Run("invalid value is an error", func(t *testing.T) {
		t.Setenv("XR_JOBS", "0")
		c, _ := newCmd()
		if err := applyJobsDefault(c); err == nil || !strings.Contains(err.Error(), "XR_JOBS") {
			t.Fatalf("applyJobsDefault() error = %v, want it to name XR_JOBS", err)
		}
	})

	t.Run("commands without --jobs ignore it", func(t *testing.T) {
		t.Setenv("XR_JOBS", "bogus")
		if err := applyJobsDefault(&cobra.Command{Use: "x"}); err != nil {
			t.Fatalf("applyJobsDefault() error = %v, want nil", err)
		}
	})
}
