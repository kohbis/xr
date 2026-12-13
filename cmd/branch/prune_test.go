package branch

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestPruneNeedsAJudgment(t *testing.T) {
	t.Chdir(t.TempDir()) // if the check regresses, no real repos.yaml is found

	pruneCmd.SetContext(t.Context())

	err := pruneCmd.RunE(pruneCmd, nil)
	if err == nil || !strings.Contains(err.Error(), "--merged, --pr-merged or --closed") {
		t.Fatalf("branch prune without --merged, --pr-merged or --closed: error = %v, want it to require one", err)
	}
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
}

// A finished branch is not deleted without --yes when prompting is off.
func TestPruneNonInteractiveNeedsYes(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not in PATH")
	}
	root := t.TempDir()
	seed := filepath.Join(root, "seed")
	git(t, root, "init", "-q", "-b", "main", seed)
	for _, c := range [][]string{{"config", "user.email", "xr@test"}, {"config", "user.name", "xr"}, {"config", "commit.gpgsign", "false"}, {"commit", "-q", "--allow-empty", "-m", "init"}} {
		git(t, seed, c...)
	}
	git(t, root, "clone", "-q", "--bare", seed, filepath.Join(root, "remote.git"))
	clone := filepath.Join(root, "repos", "api")
	git(t, root, "clone", "-q", filepath.Join(root, "remote.git"), clone)
	for _, c := range [][]string{
		{"config", "user.email", "xr@test"}, {"config", "user.name", "xr"}, {"config", "commit.gpgsign", "false"},
		{"checkout", "-q", "-b", "feat-merged"},
	} {
		git(t, clone, c...)
	}
	if err := os.WriteFile(filepath.Join(clone, "a.txt"), []byte("a\n"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, c := range [][]string{
		{"add", "a.txt"}, {"commit", "-q", "-m", "a"}, {"checkout", "-q", "main"},
		{"merge", "-q", "--squash", "feat-merged"}, {"commit", "-q", "-m", "feat-merged"},
		{"push", "-q", "origin", "main"}, {"fetch", "-q", "origin"},
	} {
		git(t, clone, c...)
	}
	config := "repositories:\n  - name: api\n    source: " + filepath.Join(root, "remote.git") + "\n    type: clone\n    branch: main\n"
	if err := os.WriteFile(filepath.Join(root, "repos.yaml"), []byte(config), 0644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)

	xr := &cobra.Command{Use: "xr"}
	xr.PersistentFlags().Bool("non-interactive", true, "")
	xr.PersistentFlags().Bool("yes", false, "")
	xr.AddCommand(Cmd)
	pruneMerged = true
	t.Cleanup(func() { pruneMerged = false })

	pruneCmd.SetContext(t.Context())

	err := pruneCmd.RunE(pruneCmd, nil)
	if err == nil || !strings.Contains(err.Error(), "requires --yes") {
		t.Fatalf("non-interactive branch prune: error = %v, want it to require --yes", err)
	}
	if err := exec.Command("git", "-C", clone, "rev-parse", "--verify", "--quiet", "refs/heads/feat-merged").Run(); err != nil {
		t.Errorf("feat-merged was deleted without --yes: %v", err)
	}
}
