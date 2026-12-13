package cmd

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/kohbis/xr/internal/output"
)

// With GIT_DIR and GIT_WORK_TREE exported (as in a git hook or `git rebase -x`)
// each repository must still answer for itself.
func TestExecIgnoresInheritedGitDir(t *testing.T) {
	// Not parallel: t.Setenv and shared root command state.
	dir := t.TempDir()
	branches := map[string]string{"api": "only-in-api", "web": "main"}
	for name, branch := range branches {
		repoDir := filepath.Join(dir, "repos", name)
		if err := os.MkdirAll(repoDir, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{
			{"init", "-b", branch},
			{"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "--allow-empty", "-m", "c"},
		} {
			c := exec.Command("git", args...)
			c.Dir = repoDir
			c.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null")
			if out, err := c.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
		}
	}
	cfgPath := filepath.Join(dir, "repos.yaml")
	cfg := "repositories:\n  - name: api\n    source: https://example.com/api.git\n  - name: web\n    source: https://example.com/web.git\n"
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}

	apiDir := filepath.Join(dir, "repos", "api")
	t.Setenv("GIT_DIR", filepath.Join(apiDir, ".git"))
	t.Setenv("GIT_WORK_TREE", apiDir)

	t.Cleanup(func() {
		rootCmd.SetArgs(nil)
		execJSON = false
		if err := rootCmd.PersistentFlags().Set("config", ""); err != nil {
			t.Error(err)
		}
	})
	rootCmd.SetArgs([]string{"--config", cfgPath, "exec", "--json", "--", "git", "rev-parse", "--abbrev-ref", "HEAD"})
	out, err := captureStdout(t, execute)
	if err != nil {
		t.Fatalf("exec: %v\n%s", err, out)
	}

	var result output.CommandResult
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatalf("unmarshal %q: %v", out, err)
	}
	if len(result.Repos) != 2 {
		t.Fatalf("repos = %+v, want 2", result.Repos)
	}
	data, err := json.Marshal(result.Data)
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Runs []struct {
			Repo   string `json:"name"`
			Stdout string `json:"stdout"`
		} `json:"runs"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatalf("data %s: %v", data, err)
	}
	for _, r := range payload.Runs {
		if got, want := trimNL(r.Stdout), branches[r.Repo]; got != want {
			t.Errorf("%s: branch %q, want %q (GIT_DIR leaked)", r.Repo, got, want)
		}
	}
	if len(payload.Runs) != 2 {
		t.Fatalf("runs = %s", data)
	}
}

func trimNL(s string) string {
	for len(s) > 0 && (s[len(s)-1] == '\n' || s[len(s)-1] == '\r') {
		s = s[:len(s)-1]
	}
	return s
}
