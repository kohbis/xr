package diff

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/kohbis/xr/internal/config"
	"github.com/kohbis/xr/internal/git"
	"github.com/kohbis/xr/internal/parallel"
	"github.com/kohbis/xr/internal/telemetry"
)

type FileComparison struct {
	FileName string
	Repos    []RepoFile
}

type RepoFile struct {
	Repo    string
	Path    string
	Content string
}

type PatternOccurrence struct {
	Repo    string
	File    string
	Content string
	Line    int
}

// PatternResult holds the occurrences of a pattern in one repository. Error
// is set when the repository could not be scanned; Matches is then empty.
type PatternResult struct {
	Repo    string              `json:"repo"`
	Matches []PatternOccurrence `json:"matches"`
	Error   string              `json:"error,omitempty"`
	// Duration is the wall time of the scan; it is reported as duration_ms on
	// the repository's entry, not in data.
	Duration time.Duration `json:"-"`
}

type HistoryResult struct {
	Repo  string   `json:"repo"`
	Lines []string `json:"lines"`
	// Error is set when git log could not be run in the repository.
	Error string `json:"error,omitempty"`
	// Duration is the wall time of git log in the repository.
	Duration time.Duration `json:"-"`
}

// GitDiffResult is the output of git diff in one repository.
type GitDiffResult struct {
	Repo   string `json:"repo"`
	Output string `json:"output"`
	// Stderr is what git printed on stderr: warnings, or why it failed.
	Stderr string `json:"stderr,omitempty"`
	// Error is set when git diff failed.
	Error string `json:"error,omitempty"`
	// Changed reports that git found differences: it printed some, or exited 1
	// as --quiet and --exit-code ask it to.
	Changed bool `json:"-"`
	// Duration is the wall time spent on the repository.
	Duration time.Duration `json:"-"`
}

// RepoTiming is what one repository contributed to a scan whose result does
// not carry a per-repository entry of its own.
type RepoTiming struct {
	Repo     string
	Duration time.Duration
}

// repoTarget is one repository a scan covers.
type repoTarget struct {
	name   string
	path   string
	branch string // as configured in repos.yaml
}

// repoTargets returns the repositories to scan in configuration order, applying
// the filter and leaving out the ones missing from the workspace.
func repoTargets(cfg *config.Config, wsDir string, repoFilter []string) []repoTarget {
	var targets []repoTarget
	for _, repo := range cfg.Select(repoFilter) {
		repoPath := filepath.Join(wsDir, repo.Path)
		if _, err := os.Stat(repoPath); os.IsNotExist(err) {
			continue
		}
		targets = append(targets, repoTarget{name: repo.Name, path: repoPath, branch: repo.Branch})
	}
	return targets
}

// scanRepos runs fn for each target with at most jobs workers and returns the
// values in configuration order, so concurrency never reorders results.
func scanRepos[T any](targets []repoTarget, jobs int, fn func(repoTarget) T) []T {
	return parallel.Results(len(targets), jobs, func(i int) T {
		return fn(targets[i])
	})
}

// CompareFile finds fileName in each repository and returns the comparison
// along with how long each scanned repository took, in configuration order.
func CompareFile(ctx context.Context, cfg *config.Config, wsDir, fileName string, repoFilter []string, jobs int) ([]FileComparison, []RepoTiming) {
	targets := repoTargets(cfg, wsDir, repoFilter)

	type scan struct {
		files []RepoFile
		took  time.Duration
	}
	perRepo := scanRepos(targets, jobs, func(t repoTarget) scan {
		rctx, span := telemetry.StartRepo(ctx, t.name)
		start := time.Now()
		files := compareRepo(rctx, t, fileName)
		took := time.Since(start)
		span.EndRepo("ok", nil)
		return scan{files: files, took: took}
	})

	var repoFiles []RepoFile
	timings := make([]RepoTiming, 0, len(perRepo))
	for i, sc := range perRepo {
		repoFiles = append(repoFiles, sc.files...)
		timings = append(timings, RepoTiming{Repo: targets[i].name, Duration: sc.took})
	}

	var comparisons []FileComparison
	if len(repoFiles) >= 2 {
		comparisons = append(comparisons, FileComparison{
			FileName: fileName,
			Repos:    repoFiles,
		})
	}

	return comparisons, timings
}

// compareRepo returns the copies of fileName found in one repository.
func compareRepo(ctx context.Context, t repoTarget, fileName string) []RepoFile {
	var found []string
	err := walkFiles(ctx, t.path, walkOptions{}, func(rel, abs string) error {
		if path.Base(rel) == fileName {
			found = append(found, abs)
		}
		return nil
	})
	if err != nil {
		return nil
	}

	var files []RepoFile
	for _, f := range found {
		content, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		relPath := strings.TrimPrefix(f, t.path+"/")
		files = append(files, RepoFile{
			Repo:    t.name,
			Path:    relPath,
			Content: string(content),
		})
	}
	return files
}

// SearchPattern reports where pattern occurs in each repository, in the order
// the repositories are configured. Repositories missing from the workspace are
// left out; a repository that could not be scanned is reported with Error set.
func SearchPattern(ctx context.Context, cfg *config.Config, wsDir, pattern string, repoFilter []string, jobs int) ([]PatternResult, error) {
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, fmt.Errorf("invalid pattern: %w", err)
	}

	targets := repoTargets(cfg, wsDir, repoFilter)

	results := scanRepos(targets, jobs, func(t repoTarget) PatternResult {
		rctx, span := telemetry.StartRepo(ctx, t.name)
		start := time.Now()
		result := PatternResult{Repo: t.name, Matches: []PatternOccurrence{}}
		err := walkFiles(rctx, t.path, walkOptions{skipHidden: true}, func(rel, abs string) error {
			f, err := os.Open(abs)
			if err != nil {
				return nil
			}
			defer func() { _ = f.Close() }()

			scanner := bufio.NewScanner(f)
			lineNum := 0
			for scanner.Scan() {
				lineNum++
				line := scanner.Text()
				if re.MatchString(line) {
					result.Matches = append(result.Matches, PatternOccurrence{
						Repo:    t.name,
						File:    rel,
						Line:    lineNum,
						Content: line,
					})
				}
			}
			return nil
		})
		if err != nil {
			result.Error = err.Error()
		}
		result.Duration = time.Since(start)
		span.EndRepo(scanStatus(len(result.Matches), err, "matched"), err)
		return result
	})

	return results, nil
}

func SearchHistoryResults(ctx context.Context, cfg *config.Config, wsDir, query string, repoFilter []string, jobs int) []HistoryResult {
	targets := repoTargets(cfg, wsDir, repoFilter)

	results := scanRepos(targets, jobs, func(t repoTarget) HistoryResult {
		rctx, span := telemetry.StartRepo(ctx, t.name)
		start := time.Now()
		out, err := git.RunOutput(rctx, t.path, "log", "--all", "--oneline", "--grep="+query)
		took := time.Since(start)
		if err != nil {
			span.EndRepo("failed", err)
			return HistoryResult{
				Repo:     t.name,
				Lines:    []string{},
				Error:    fmt.Sprintf("git log: %v", err),
				Duration: took,
			}
		}
		lines := []string{}
		if len(out) > 0 {
			for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
				if strings.TrimSpace(line) != "" {
					lines = append(lines, line)
				}
			}
		}
		span.EndRepo(scanStatus(len(lines), nil, "ok"), nil)
		return HistoryResult{Repo: t.name, Lines: lines, Duration: took}
	})

	return results
}

// GitDiff runs git diff in each repository workspace directory, forwarding
// args to git diff, and returns the output per repository in configuration
// order. Use an empty repoFilter to include all configured repos that exist on
// disk. git's exit status 1 (differences found) is not an error.
//
// With fromBase each repository is compared with the merge base of HEAD and
// git.DefaultBase, so commits made since then are included. A repository whose
// base cannot be resolved is reported with Error set.
func GitDiff(ctx context.Context, cfg *config.Config, wsDir string, repoFilter []string, gitArgs []string, fromBase bool, jobs int) []GitDiffResult {
	targets := repoTargets(cfg, wsDir, repoFilter)

	return scanRepos(targets, jobs, func(t repoTarget) (result GitDiffResult) {
		start := time.Now()
		defer func() { result.Duration = time.Since(start) }()
		result.Repo = t.name
		rctx, span := telemetry.StartRepo(ctx, t.name)
		gitCmd := []string{"-c", "core.pager=cat", "diff"}
		if fromBase {
			base, err := git.DefaultBase(rctx, t.path, t.branch)
			if err == nil && base == "" {
				err = errors.New("no base branch: set branch in repos.yaml, or run 'git remote set-head origin --auto'")
			}
			if err != nil {
				result.Error = err.Error()
				span.EndRepo("failed", err)
				return result
			}
			gitCmd = append(gitCmd, "--merge-base", base)
		}
		gitCmd = append(gitCmd, gitArgs...)
		var stdout, stderr bytes.Buffer
		err := git.RunWithIOOK(rctx, t.path, []int{1}, &stdout, &stderr, gitCmd...)
		result.Output, result.Stderr = stdout.String(), stderr.String()
		result.Changed = stdout.Len() > 0
		if err != nil {
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
				result.Changed = true
			} else {
				result.Error = fmt.Sprintf("git diff: %v", err)
			}
		}
		if result.Error != "" {
			span.EndRepo("failed", err)
		} else {
			span.EndRepo("ok", nil)
		}
		return result
	})
}

// scanStatus is a scanned repository's status in --json output. okStatus is
// the command's word for a repository with matches.
func scanStatus(matches int, err error, okStatus string) string {
	switch {
	case err != nil:
		return "failed"
	case matches == 0:
		return "no_matches"
	}
	return okStatus
}

func DiffFiles(ctx context.Context, file1, file2 RepoFile) (string, error) {
	tmpDir, err := os.MkdirTemp("", "xr-diff-")
	if err != nil {
		return "", fmt.Errorf("create temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	f1Path := filepath.Join(tmpDir, "a_"+filepath.Base(file1.Path))
	f2Path := filepath.Join(tmpDir, "b_"+filepath.Base(file2.Path))

	if err := os.WriteFile(f1Path, []byte(file1.Content), 0600); err != nil {
		return "", fmt.Errorf("write %s: %w", f1Path, err)
	}

	if err := os.WriteFile(f2Path, []byte(file2.Content), 0600); err != nil {
		return "", fmt.Errorf("write %s: %w", f2Path, err)
	}

	cmd := exec.Command("diff", "-u",
		fmt.Sprintf("--label=%s:%s", file1.Repo, file1.Path),
		fmt.Sprintf("--label=%s:%s", file2.Repo, file2.Path),
		f1Path, f2Path)
	_, end := telemetry.StartProcess(ctx, cmd, 1)
	out, err := cmd.Output() // diff returns exit code 1 when files differ
	end(err)

	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return string(out), nil
		}
		return "", fmt.Errorf("diff: %w", err)
	}
	return string(out), nil
}
