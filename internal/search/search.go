package search

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kohbis/xr/internal/config"
	"github.com/kohbis/xr/internal/git"
	"github.com/kohbis/xr/internal/parallel"
	"github.com/kohbis/xr/internal/telemetry"
)

type Options struct {
	RepoFilter []string
	Pattern    string
	Globs      []string // see matchGlobs
	Context    int
	IgnoreCase bool
	UseRegex   bool

	// Rev names the commit whose files are searched. Empty searches the
	// working tree.
	Rev string

	// Jobs is the number of repositories searched concurrently. Values below 2
	// search them one at a time.
	Jobs int

	// OnRepoSearched is called once for each repository that was searched,
	// with the wall time its search took and the error that stopped it, or nil.
	// A failed repository does not stop the search of the rest. Repositories
	// missing from the workspace are not searched and not reported. It is
	// called from the caller's goroutine in configuration order, whatever
	// order the repositories were searched in.
	OnRepoSearched func(repo string, d time.Duration, err error)
}

type Match struct {
	Repo      string
	File      string
	Content   string
	Line      int
	IsContext bool
}

// FileMatches is how many lines of one file matched.
type FileMatches struct {
	Repo    string `json:"repo"`
	File    string `json:"file"`
	Matches int    `json:"matches"`
}

// Files reduces matches, ordered as Search returns them, to one entry per file.
// Context lines are not counted.
func Files(matches []Match) []FileMatches {
	files := []FileMatches{}
	for _, m := range matches {
		if m.IsContext {
			continue
		}
		if n := len(files); n > 0 && files[n-1].Repo == m.Repo && files[n-1].File == m.File {
			files[n-1].Matches++
			continue
		}
		files = append(files, FileMatches{Repo: m.Repo, File: m.File, Matches: 1})
	}
	return files
}

func Search(ctx context.Context, cfg *config.Config, wsDir string, opts Options) ([]Match, error) {
	type target struct {
		name string
		path string
	}

	var targets []target
	for _, repo := range cfg.Select(opts.RepoFilter) {
		repoPath := filepath.Join(wsDir, repo.Path)
		if _, err := os.Stat(repoPath); os.IsNotExist(err) {
			continue
		}
		targets = append(targets, target{name: repo.Name, path: repoPath})
	}

	type result struct {
		matches []Match
		err     error
		took    time.Duration
	}
	results := parallel.Results(len(targets), opts.Jobs, func(i int) result {
		start := time.Now()
		rctx, span := telemetry.StartRepo(ctx, targets[i].name)
		repoMatches, err := searchRepoFunc(rctx, targets[i].name, targets[i].path, opts)
		span.EndRepo(searchStatus(len(repoMatches), err), err)
		return result{matches: repoMatches, err: err, took: time.Since(start)}
	})

	// Reported in configuration order, so the matches and the callbacks come
	// out the same whether or not the repositories were searched at once.
	var matches []Match
	for i, r := range results {
		if opts.OnRepoSearched != nil {
			opts.OnRepoSearched(targets[i].name, r.took, r.err)
		}
		if r.err != nil {
			continue
		}
		matches = append(matches, r.matches...)
	}

	return matches, nil
}

// searchRepoFunc is the per-repository search Search runs. It is a variable so
// tests can drive the failure path, the way isRipgrepAvailable lets them drive
// the engine choice.
var searchRepoFunc = searchRepo

// searchRepo searches one repository with whichever engine is available. Both
// engines are given the same file list, so the results do not depend on
// ripgrep being installed.
func searchRepo(ctx context.Context, repoName, repoPath string, opts Options) ([]Match, error) {
	if opts.Rev != "" {
		matches, err := searchRev(ctx, repoName, repoPath, opts)
		sortMatches(matches)
		return matches, err
	}
	files, err := listFiles(ctx, repoPath, opts.Globs)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, nil
	}
	var matches []Match
	if isRipgrepAvailable() {
		matches, err = searchWithRipgrep(ctx, repoName, repoPath, files, opts)
	} else {
		matches, err = searchBuiltin(repoName, repoPath, files, opts)
	}
	if err != nil {
		return nil, err
	}

	// ripgrep searches the batch in parallel and reports files in whatever
	// order the workers finish, so order the results here. Both engines then
	// produce the same sequence, and repeated runs produce it identically.
	sortMatches(matches)
	return matches, nil
}

func sortMatches(matches []Match) {
	slices.SortStableFunc(matches, func(a, b Match) int {
		if a.File != b.File {
			return cmp.Compare(a.File, b.File)
		}
		return cmp.Compare(a.Line, b.Line)
	})
}

// searchRev searches the files of the commit opts.Rev names. It always uses the
// builtin engine: ripgrep cannot read git objects, and git grep has its own
// regular expression syntax.
func searchRev(ctx context.Context, repoName, repoPath string, opts Options) ([]Match, error) {
	pattern, err := compilePattern(opts)
	if err != nil {
		return nil, err
	}
	blobs, err := git.ListBlobs(ctx, repoPath, opts.Rev)
	if err != nil {
		return nil, err
	}
	kept := blobs[:0]
	for _, b := range blobs {
		ok, err := matchGlobs(opts.Globs, b.Path)
		if err != nil {
			return nil, err
		}
		if ok {
			kept = append(kept, b)
		}
	}
	var matches []Match
	err = git.ReadBlobs(ctx, repoPath, kept, func(b git.Blob, content []byte) {
		matches = append(matches, searchContent(repoName, b.Path, content, pattern, opts.Context)...)
	})
	if err != nil {
		return nil, err
	}
	return matches, nil
}

// isRipgrepAvailable reports whether the ripgrep binary can be used. It is a
// variable so tests can exercise both engines on the same fixture.
var isRipgrepAvailable = func() bool {
	_, err := exec.LookPath("rg")
	return err == nil
}

// Field separators handed to ripgrep in place of ":" and "-". Both are
// characters that cannot occur in a path or in a line of text, so the output
// parses unambiguously no matter what the file names or matches contain.
const (
	ripgrepMatchSep   = "\x1f"
	ripgrepContextSep = "\x1e"
)

// ripgrepArgvBudget caps the bytes of file paths passed to one ripgrep call,
// well below the system limit on argument size, so a repository with many
// files is searched in several batches rather than failing to start.
const ripgrepArgvBudget = 64 << 10

func searchWithRipgrep(ctx context.Context, repoName, repoPath string, files []string, opts Options) ([]Match, error) {
	base := []string{
		"--line-number",
		"--with-filename",
		"--no-heading",
		"--color=never",
		"--field-match-separator=" + ripgrepMatchSep,
		"--field-context-separator=" + ripgrepContextSep,
	}
	if opts.IgnoreCase {
		base = append(base, "--ignore-case")
	}
	if opts.Context > 0 {
		base = append(base, fmt.Sprintf("--context=%d", opts.Context))
	}
	if !opts.UseRegex {
		base = append(base, "--fixed-strings")
	}
	// -e keeps a pattern that starts with a dash from being read as a flag.
	base = append(base, "-e", opts.Pattern, "--")

	var matches []Match
	for _, batch := range batchFiles(files, ripgrepArgvBudget) {
		out, err := runRipgrep(ctx, repoPath, base, batch)
		if err != nil {
			// One file it cannot read fails the whole batch, where the builtin
			// engine skips the file. Files are only opened to check once that
			// happened: doing it for every search is slow.
			readable := slices.DeleteFunc(slices.Clone(batch), func(rel string) bool {
				return !isReadable(filepath.Join(repoPath, filepath.FromSlash(rel)))
			})
			if len(readable) == len(batch) {
				return nil, err
			}
			if len(readable) == 0 {
				continue // without paths ripgrep would search the directory
			}
			if out, err = runRipgrep(ctx, repoPath, base, readable); err != nil {
				return nil, err
			}
		}
		matches = append(matches, parseRipgrepOutput(repoName, string(out))...)
	}
	return matches, nil
}

// runRipgrep returns what ripgrep prints for files, which is nothing when none
// of them matches.
func runRipgrep(ctx context.Context, repoPath string, args, files []string) ([]byte, error) {
	cmd := exec.Command("rg", slices.Concat(args, files)...)
	// Paths are relative, so ripgrep reports them relative too.
	cmd.Dir = repoPath
	_, end := telemetry.StartProcess(ctx, cmd, 1) // 1: no match
	out, err := cmd.Output()
	end(err)
	var exitErr *exec.ExitError
	if err != nil && (!errors.As(err, &exitErr) || exitErr.ExitCode() != 1) {
		return nil, fmt.Errorf("ripgrep: %w", err)
	}
	return out, nil
}

func isReadable(p string) bool {
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	_ = f.Close()
	return true
}

// batchFiles splits paths into groups whose combined length stays within
// budget, so each ripgrep invocation has a bounded argument list.
func batchFiles(files []string, budget int) [][]string {
	var batches [][]string
	var current []string
	size := 0
	for _, f := range files {
		// A single path longer than the budget still has to go somewhere.
		if len(current) > 0 && size+len(f)+1 > budget {
			batches = append(batches, current)
			current, size = nil, 0
		}
		current = append(current, f)
		size += len(f) + 1
	}
	if len(current) > 0 {
		batches = append(batches, current)
	}
	return batches
}

// parseRipgrepOutput turns ripgrep's output into matches. Each line is
// "path SEP line SEP content", with the separator saying whether it is a match
// or a context line. Anything else — the "--" between context groups, or the
// note ripgrep prints for a binary file — does not have that shape and is
// dropped.
func parseRipgrepOutput(repoName, out string) []Match {
	var matches []Match
	for _, line := range strings.Split(out, "\n") {
		if line == "" {
			continue
		}
		m, ok := parseRipgrepLine(repoName, line)
		if !ok {
			continue
		}
		matches = append(matches, m)
	}
	return matches
}

func parseRipgrepLine(repoName, line string) (Match, bool) {
	sep, isContext := ripgrepMatchSep, false
	if !strings.Contains(line, ripgrepMatchSep) {
		sep, isContext = ripgrepContextSep, true
	}

	parts := strings.SplitN(line, sep, 3)
	if len(parts) < 3 {
		return Match{}, false
	}
	lineNum, err := strconv.Atoi(parts[1])
	if err != nil {
		return Match{}, false
	}
	return Match{
		Repo:      repoName,
		File:      parts[0],
		Line:      lineNum,
		Content:   parts[2],
		IsContext: isContext,
	}, true
}

// compilePattern is opts.Pattern as the builtin engine matches it.
func compilePattern(opts Options) (*regexp.Regexp, error) {
	patternStr := opts.Pattern
	if !opts.UseRegex {
		patternStr = regexp.QuoteMeta(patternStr)
	}
	flags := ""
	if opts.IgnoreCase {
		flags = "(?i)"
	}
	pattern, err := regexp.Compile(flags + patternStr)
	if err != nil {
		return nil, fmt.Errorf("invalid pattern: %w", err)
	}
	return pattern, nil
}

func searchBuiltin(repoName, repoPath string, files []string, opts Options) ([]Match, error) {
	pattern, err := compilePattern(opts)
	if err != nil {
		return nil, err
	}

	var matches []Match
	for _, rel := range files {
		fileMatches, err := searchFile(repoName, rel, filepath.Join(repoPath, filepath.FromSlash(rel)), pattern, opts.Context)
		if err != nil {
			continue
		}
		matches = append(matches, fileMatches...)
	}
	return matches, nil
}

func searchFile(repoName, rel, filePath string, pattern *regexp.Regexp, contextLines int) ([]Match, error) {
	content, err := os.ReadFile(filePath)
	if err != nil {
		return nil, err
	}
	return searchContent(repoName, rel, content, pattern, contextLines), nil
}

// searchContent returns the matches in the content of one file, along with the
// requested context lines. Binary files are skipped, matching what ripgrep
// reports for them.
func searchContent(repoName, rel string, content []byte, pattern *regexp.Regexp, contextLines int) []Match {
	if isBinary(content) {
		return nil
	}

	lines := strings.Split(strings.TrimSuffix(string(content), "\n"), "\n")
	if len(lines) == 1 && lines[0] == "" {
		return nil
	}

	var matches []Match
	emittedLines := make(map[int]bool)
	for i, line := range lines {
		if !pattern.MatchString(line) {
			continue
		}
		start := max(0, i-contextLines)
		end := min(len(lines)-1, i+contextLines)
		for j := start; j <= end; j++ {
			if emittedLines[j] {
				continue
			}
			matches = append(matches, Match{
				Repo:    repoName,
				File:    rel,
				Line:    j + 1,
				Content: lines[j],
				// Another match can fall inside the context of this one.
				IsContext: !pattern.MatchString(lines[j]),
			})
			emittedLines[j] = true
		}
	}
	return matches
}

// searchStatus is the repository's status in --json output.
func searchStatus(matches int, err error) string {
	switch {
	case err != nil:
		return "failed"
	case matches > 0:
		return "matched"
	}
	return "no_matches"
}
