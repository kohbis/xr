package search

import (
	"cmp"
	"context"
	"os"
	"path/filepath"
	"slices"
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
// tests can drive the failure path.
var searchRepoFunc = searchRepo

// searchRepo searches one repository: the files git knows about in its working
// tree, or the files of opts.Rev.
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
	matches, err := searchFiles(repoName, repoPath, files, opts)
	if err != nil {
		return nil, err
	}
	// Ordered by path, as --rev is, whatever order git listed the files in.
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

// searchRev searches the files of the commit opts.Rev names, read from git
// rather than the working tree. git grep is not used: it has its own regular
// expression syntax.
func searchRev(ctx context.Context, repoName, repoPath string, opts Options) ([]Match, error) {
	m, err := compileMatcher(opts)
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
		matches = append(matches, searchContent(repoName, b.Path, content, m, opts.Context)...)
	})
	if err != nil {
		return nil, err
	}
	return matches, nil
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
