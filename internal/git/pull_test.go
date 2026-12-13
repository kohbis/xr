package git

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// publishPullHead pushes, as refs/pull/<number>/head on origin, a commit made
// on top of base in another clone, so dir never has it. It returns that commit.
func publishPullHead(t *testing.T, dir, base, number string) string {
	t.Helper()
	ref := "refs/pull/" + number + "/head"
	runGit(t, dir, "push", "-q", "origin", base+":"+ref)

	other := filepath.Join(t.TempDir(), "other")
	runGit(t, filepath.Dir(other), "clone", "-q", remotePathFromOrigin(t, dir), other)
	configGitIdentity(t, other)
	runGit(t, other, "fetch", "-q", "origin", ref)
	runGit(t, other, "checkout", "-q", "--detach", "FETCH_HEAD")
	writeFile(t, other, "review.txt", "review\n")
	runGit(t, other, "add", "review.txt")
	runGit(t, other, "commit", "-q", "-m", "review")
	runGit(t, other, "push", "-q", "origin", "HEAD:"+ref)
	return strings.TrimSpace(runGit(t, other, "rev-parse", "HEAD"))
}

func TestContainedInPullHead(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not in PATH")
	}
	dir := setupTrackedRepo(t)
	tip := strings.TrimSpace(runGit(t, dir, "rev-parse", "HEAD"))
	ahead := publishPullHead(t, dir, tip, "1")

	writeFile(t, dir, "local.txt", "local\n")
	runGit(t, dir, "add", "local.txt")
	runGit(t, dir, "commit", "-q", "-m", "local")
	moved := strings.TrimSpace(runGit(t, dir, "rev-parse", "HEAD"))

	tests := []struct {
		name   string
		commit string
		number int
		head   string
		want   bool
	}{
		{name: "equal", commit: tip, number: 1, head: tip, want: true},
		{name: "head ahead, only on origin", commit: tip, number: 1, head: ahead, want: true},
		{name: "commit not in head", commit: moved, number: 1, head: ahead, want: false},
	}
	for _, tt := range tests {
		got, err := ContainedInPullHead(t.Context(), dir, tt.commit, tt.number, tt.head)
		if err != nil {
			t.Fatalf("%s: ContainedInPullHead() error = %v", tt.name, err)
		}
		if got != tt.want {
			t.Errorf("%s: ContainedInPullHead() = %v, want %v", tt.name, got, tt.want)
		}
	}

	if refs := runGit(t, dir, "for-each-ref", "refs/pull"); refs != "" {
		t.Errorf("fetching the pull request head created refs:\n%s", refs)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git", "FETCH_HEAD")); err == nil {
		t.Error("fetching the pull request head wrote FETCH_HEAD")
	}
}

func TestContainedInPullHead_Unfetchable(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not in PATH")
	}
	dir := setupTrackedRepo(t)
	tip := strings.TrimSpace(runGit(t, dir, "rev-parse", "HEAD"))

	_, err := ContainedInPullHead(t.Context(), dir, tip, 99, strings.Repeat("f", 40))
	if err == nil || !strings.Contains(err.Error(), "refs/pull/99/head") {
		t.Errorf("ContainedInPullHead() with no such pull request: error = %v, want a fetch error naming refs/pull/99/head", err)
	}
}
