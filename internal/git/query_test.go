package git

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestListFiles_ConflictedFileIsListedOnce(t *testing.T) {
	repo := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		args = append([]string{"-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)
		if out, err := RunCombinedOutput(t.Context(), repo, args...); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	commit := func(content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
		run("add", "-A")
		run("commit", "-q", "-m", content)
	}
	run("init", "-q", "-b", "main")
	commit("base\n")
	run("switch", "-q", "-c", "side")
	commit("side\n")
	run("switch", "-q", "main")
	commit("main\n")
	if err := Run(t.Context(), repo, "-c", "user.name=t", "-c", "user.email=t@t", "merge", "side"); err == nil {
		t.Fatal("merge succeeded, want a conflict")
	}

	files, err := ListFiles(t.Context(), repo)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"a.txt"}; !slices.Equal(files, want) {
		t.Errorf("ListFiles() = %q, want %q", files, want)
	}
}
