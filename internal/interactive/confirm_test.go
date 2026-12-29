package interactive

import (
	"os"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// newRootWithGlobalFlags builds the command tree ConfirmOrYes reads
// its flags from: --non-interactive and --yes live on the root command.
func newRootWithGlobalFlags(t *testing.T, nonInteractive, yes bool) *cobra.Command {
	t.Helper()
	root := &cobra.Command{Use: "xr"}
	root.PersistentFlags().Bool("non-interactive", false, "")
	root.PersistentFlags().Bool("yes", false, "")
	if nonInteractive {
		if err := root.PersistentFlags().Set("non-interactive", "true"); err != nil {
			t.Fatal(err)
		}
	}
	if yes {
		if err := root.PersistentFlags().Set("yes", "true"); err != nil {
			t.Fatal(err)
		}
	}
	child := &cobra.Command{Use: "gitignore"}
	root.AddCommand(child)
	return child
}

func TestConfirmOrYes_YesApplies(t *testing.T) {
	cmd := newRootWithGlobalFlags(t, true, true)

	confirmed, err := ConfirmOrYes(cmd, "gitignore", "Proceed")
	if err != nil {
		t.Fatalf("ConfirmOrYes() error = %v", err)
	}
	if !confirmed {
		t.Error("--yes should confirm without prompting")
	}
}

func TestConfirmOrYes_NonInteractiveRequiresYes(t *testing.T) {
	cmd := newRootWithGlobalFlags(t, true, false)

	_, err := ConfirmOrYes(cmd, "gitignore", "Proceed")
	if err == nil {
		t.Fatal("expected an error when prompting is impossible and --yes is absent")
	}
	if want := "non-interactive gitignore requires --yes"; err.Error() != want {
		t.Errorf("ConfirmOrYes() error = %q, want %q", err, want)
	}
}

// Without a terminal on stdin — a CI run with stdin redirected — the command
// must fail rather than read EOF and quietly decide "no", which is what
// reading stdin directly used to do.
func TestConfirmOrYes_NoTTYFailsInsteadOfAnsweringNo(t *testing.T) {
	// A regular file is not a character device, so the TTY check sees no
	// terminal. go test leaves stdin on /dev/null, which would look like one.
	f, err := os.CreateTemp(t.TempDir(), "stdin")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	original := os.Stdin
	os.Stdin = f
	t.Cleanup(func() { os.Stdin = original })

	cmd := newRootWithGlobalFlags(t, false, false)

	if _, err := ConfirmOrYes(cmd, "gitignore", "Proceed"); err == nil {
		t.Fatal("expected an error when stdin is not a terminal and --yes is absent")
	} else if !strings.Contains(err.Error(), "--yes") {
		t.Errorf("error should name the flag to pass, got %q", err)
	}
}
