package git

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestParseStatusV2(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		out  string
		want statusV2
	}{
		{
			name: "clean, upstream equal",
			out:  "# branch.oid 0123abcd\x00# branch.head main\x00# branch.upstream origin/main\x00# branch.ab +0 -0\x00",
			want: statusV2{branch: "main", hasHead: true, upstreamMark: "="},
		},
		{
			name: "ahead and behind, stash",
			out:  "# branch.oid 0123abcd\x00# branch.head main\x00# branch.ab +2 -1\x00# stash 3\x00",
			want: statusV2{branch: "main", hasHead: true, hasStash: true, upstreamMark: "<>"},
		},
		{
			name: "ahead",
			out:  "# branch.oid 0123abcd\x00# branch.head main\x00# branch.ab +1 -0\x00",
			want: statusV2{branch: "main", hasHead: true, upstreamMark: ">"},
		},
		{
			name: "behind",
			out:  "# branch.oid 0123abcd\x00# branch.head main\x00# branch.ab +0 -4\x00",
			want: statusV2{branch: "main", hasHead: true, upstreamMark: "<"},
		},
		{
			name: "upstream gone, no counts",
			out:  "# branch.oid 0123abcd\x00# branch.head main\x00# branch.upstream origin/gone\x00",
			want: statusV2{branch: "main", hasHead: true},
		},
		{
			name: "unborn branch",
			out:  "# branch.oid (initial)\x00# branch.head main\x00",
			want: statusV2{branch: "main"},
		},
		{
			name: "detached",
			out:  "# branch.oid 0123abcd\x00# branch.head (detached)\x00",
			want: statusV2{branch: "(detached)", hasHead: true},
		},
		{
			name: "staged only",
			out:  "1 M. N... 100644 100644 100644 aaa bbb staged.txt\x00",
			want: statusV2{flags: worktreeFlags{hasStaged: true}},
		},
		{
			name: "modified only",
			out:  "1 .M N... 100644 100644 100644 aaa aaa README.md\x00",
			want: statusV2{flags: worktreeFlags{hasModified: true}},
		},
		{
			name: "untracked only",
			out:  "? new.txt\x00",
			want: statusV2{flags: worktreeFlags{hasUntracked: true}},
		},
		{
			// The original path of a rename is its own record; a name that
			// looks like an untracked entry must not be read as one.
			name: "rename skips its original path",
			out:  "2 R. N... 100644 100644 100644 aaa aaa R100 new name\x00? looks untracked\x00",
			want: statusV2{flags: worktreeFlags{hasStaged: true}},
		},
		{
			name: "unmerged counts as staged and modified",
			out:  "u UU N... 100644 100644 100644 100644 aaa bbb ccc conflict.txt\x00",
			want: statusV2{flags: worktreeFlags{hasStaged: true, hasModified: true}},
		},
		{
			name: "ignored entries do not count",
			out:  "! build/\x00",
			want: statusV2{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := parseStatusV2([]byte(tt.out)); got != tt.want {
				t.Fatalf("parseStatusV2() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestGitVersionAtLeast(t *testing.T) {
	t.Parallel()

	tests := []struct {
		out  string
		want bool
	}{
		{"git version 2.35.0\n", true},
		{"git version 2.43.0\n", true},
		{"git version 3.0.1\n", true},
		{"git version 2.34.9\n", false},
		{"git version 1.99.0\n", false},
		{"git version 2.39.3 (Apple Git-146)\n", true},
		{"git version 2.45.0.windows.1\n", true},
		{"unexpected\n", false},
	}
	for _, tt := range tests {
		if got := gitVersionAtLeast(tt.out, 2, 35); got != tt.want {
			t.Errorf("gitVersionAtLeast(%q) = %v, want %v", tt.out, got, tt.want)
		}
	}
}

func TestComposeStatus(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		flags        worktreeFlags
		hasHead      bool
		hasStash     bool
		upstreamMark string
		want         string
	}{
		{
			name:         "clean with upstream equal",
			flags:        worktreeFlags{},
			hasHead:      true,
			hasStash:     false,
			upstreamMark: "=",
			want:         "=",
		},
		{
			name:         "modified staged untracked ahead",
			flags:        worktreeFlags{hasModified: true, hasStaged: true, hasUntracked: true},
			hasHead:      true,
			hasStash:     false,
			upstreamMark: ">",
			want:         "*+%>",
		},
		{
			name:         "no head and stash",
			flags:        worktreeFlags{},
			hasHead:      false,
			hasStash:     true,
			upstreamMark: "",
			want:         "#$",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := composeStatus(tt.flags, tt.hasHead, tt.hasStash, tt.upstreamMark)
			if got != tt.want {
				t.Fatalf("composeStatus() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestInspect_Upstream(t *testing.T) {
	t.Run("equal", func(t *testing.T) {
		repoPath := setupTrackedRepo(t)
		got := inspectStatus(t, repoPath)
		if got != "=" {
			t.Fatalf("Inspect() status = %q, want %q", got, "=")
		}
	})

	t.Run("ahead", func(t *testing.T) {
		repoPath := setupTrackedRepo(t)
		writeFile(t, repoPath, "ahead.txt", "ahead\n")
		runGit(t, repoPath, "add", "ahead.txt")
		runGit(t, repoPath, "commit", "-m", "ahead commit")

		got := inspectStatus(t, repoPath)
		if got != ">" {
			t.Fatalf("Inspect() status = %q, want %q", got, ">")
		}
	})

	t.Run("behind", func(t *testing.T) {
		repoPath := setupTrackedRepo(t)
		remotePath := remotePathFromOrigin(t, repoPath)
		pushedPath := setupCloneFromRemote(t, remotePath, "pusher")

		writeFile(t, pushedPath, "behind.txt", "behind\n")
		runGit(t, pushedPath, "add", "behind.txt")
		runGit(t, pushedPath, "commit", "-m", "remote commit")
		runGit(t, pushedPath, "push", "origin", "main")
		runGit(t, repoPath, "fetch", "origin")

		got := inspectStatus(t, repoPath)
		if got != "<" {
			t.Fatalf("Inspect() status = %q, want %q", got, "<")
		}
	})

	t.Run("diverged", func(t *testing.T) {
		repoPath := setupTrackedRepo(t)
		remotePath := remotePathFromOrigin(t, repoPath)
		pushedPath := setupCloneFromRemote(t, remotePath, "pusher")

		writeFile(t, repoPath, "local.txt", "local\n")
		runGit(t, repoPath, "add", "local.txt")
		runGit(t, repoPath, "commit", "-m", "local commit")

		writeFile(t, pushedPath, "remote.txt", "remote\n")
		runGit(t, pushedPath, "add", "remote.txt")
		runGit(t, pushedPath, "commit", "-m", "remote commit")
		runGit(t, pushedPath, "push", "origin", "main")
		runGit(t, repoPath, "fetch", "origin")

		got := inspectStatus(t, repoPath)
		if got != "<>" {
			t.Fatalf("Inspect() status = %q, want %q", got, "<>")
		}
	})
}

func inspectStatus(t *testing.T, repoPath string) string {
	t.Helper()
	snapshot, err := Inspect(t.Context(), repoPath)
	if err != nil {
		t.Fatalf("Inspect() error = %v", err)
	}
	return snapshot.Status
}

func TestInspect(t *testing.T) {
	t.Run("clean tracked repository", func(t *testing.T) {
		repoPath := setupTrackedRepo(t)
		snapshot, err := Inspect(t.Context(), repoPath)
		if err != nil {
			t.Fatalf("Inspect() error = %v", err)
		}
		if snapshot.CurrentBranch != "main" || snapshot.Status != "=" {
			t.Fatalf("Inspect() = %+v, want branch main, status =", snapshot)
		}
	})

	t.Run("modified, staged, untracked and stash", func(t *testing.T) {
		repoPath := setupTrackedRepo(t)
		writeFile(t, repoPath, "stashed.txt", "stash me\n")
		runGit(t, repoPath, "stash", "push", "--include-untracked")
		writeFile(t, repoPath, "README.md", "changed\n")
		writeFile(t, repoPath, "staged.txt", "staged\n")
		runGit(t, repoPath, "add", "staged.txt")
		writeFile(t, repoPath, "new.txt", "new\n")

		if got, want := inspectStatus(t, repoPath), "*+$%="; got != want {
			t.Fatalf("Inspect() status = %q, want %q", got, want)
		}
	})

	t.Run("stash found without the porcelain stash line", func(t *testing.T) {
		// As on git before 2.35: the stash comes from refs/stash instead.
		showsStashOnce = sync.Once{}
		showsStashOnce.Do(func() { showsStash = false })
		t.Cleanup(func() { showsStashOnce = sync.Once{} })

		repoPath := setupTrackedRepo(t)
		writeFile(t, repoPath, "README.md", "stash me\n")
		runGit(t, repoPath, "stash", "push")
		if got, want := inspectStatus(t, repoPath), "$="; got != want {
			t.Fatalf("Inspect() status = %q, want %q", got, want)
		}
	})

	t.Run("no commits yet", func(t *testing.T) {
		repoPath := t.TempDir()
		runGit(t, repoPath, "init", "-b", "trunk")
		snapshot, err := Inspect(t.Context(), repoPath)
		if err != nil {
			t.Fatalf("Inspect() error = %v", err)
		}
		if snapshot.CurrentBranch != "trunk" || snapshot.Status != "#" {
			t.Fatalf("Inspect() = %+v, want branch trunk, status #", snapshot)
		}
	})

	t.Run("detached without upstream", func(t *testing.T) {
		repoPath := setupTrackedRepo(t)
		runGit(t, repoPath, "checkout", "--detach")
		snapshot, err := Inspect(t.Context(), repoPath)
		if err != nil {
			t.Fatalf("Inspect() error = %v", err)
		}
		if snapshot.CurrentBranch != "(detached)" || snapshot.Status != StatusClean {
			t.Fatalf("Inspect() = %+v, want branch (detached), clean status", snapshot)
		}
	})

	t.Run("not a repository", func(t *testing.T) {
		if _, err := Inspect(t.Context(), t.TempDir()); err == nil {
			t.Fatal("Inspect() error = nil, want an error outside a repository")
		}
	})

	t.Run("missing directory", func(t *testing.T) {
		if _, err := Inspect(t.Context(), filepath.Join(t.TempDir(), "absent")); err == nil {
			t.Fatal("Inspect() error = nil, want an error for a missing directory")
		}
	})
}

func TestIsDirty(t *testing.T) {
	repoPath := setupTrackedRepo(t)
	dirty, err := IsDirty(t.Context(), repoPath)
	if err != nil || dirty {
		t.Fatalf("IsDirty() = %v, %v; want false, nil", dirty, err)
	}
	writeFile(t, repoPath, "new.txt", "new\n")
	dirty, err = IsDirty(t.Context(), repoPath)
	if err != nil || !dirty {
		t.Fatalf("IsDirty() = %v, %v; want true, nil", dirty, err)
	}
}

func setupTrackedRepo(t *testing.T) string {
	t.Helper()

	base := t.TempDir()
	remotePath := filepath.Join(base, "remote.git")
	runGit(t, base, "init", "--bare", remotePath)

	seedPath := filepath.Join(base, "seed")
	runGit(t, base, "init", seedPath)
	configGitIdentity(t, seedPath)
	writeFile(t, seedPath, "README.md", "seed\n")
	runGit(t, seedPath, "add", "README.md")
	runGit(t, seedPath, "commit", "-m", "initial commit")
	runGit(t, seedPath, "branch", "-M", "main")
	runGit(t, seedPath, "remote", "add", "origin", remotePath)
	runGit(t, seedPath, "push", "-u", "origin", "main")

	return setupCloneFromRemote(t, remotePath, "work")
}

func setupCloneFromRemote(t *testing.T, remotePath, name string) string {
	t.Helper()

	clonePath := filepath.Join(filepath.Dir(remotePath), name)
	runGit(t, filepath.Dir(remotePath), "clone", "-b", "main", "--single-branch", remotePath, clonePath)
	configGitIdentity(t, clonePath)
	return clonePath
}

func configGitIdentity(t *testing.T, repoPath string) {
	t.Helper()
	runGit(t, repoPath, "config", "user.name", "xr-test")
	runGit(t, repoPath, "config", "user.email", "xr-test@example.com")
}

func remotePathFromOrigin(t *testing.T, repoPath string) string {
	t.Helper()
	out := runGit(t, repoPath, "remote", "get-url", "origin")
	return strings.TrimSpace(out)
}

func writeFile(t *testing.T, dir, name, body string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write file %s: %v", path, err)
	}
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s (dir=%s): %v\n%s", strings.Join(args, " "), dir, err, string(out))
	}
	return string(out)
}
