package cmd

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/kohbis/xr/internal/config"

	"github.com/kohbis/xr/internal/exitcode"
	"github.com/kohbis/xr/internal/output"
	"github.com/kohbis/xr/internal/parallel"
	"github.com/kohbis/xr/internal/search"
	"github.com/kohbis/xr/internal/shellcomp"
	"github.com/spf13/cobra"
)

var (
	searchGlobs      []string
	searchFiles      bool
	searchIgnoreCase bool
	searchContext    int
	searchRegex      bool
	searchRepo       []string
	searchTags       []string
	searchJSON       bool
	searchJobs       int
	searchWorktree   string
	searchRev        string
)

var searchCmd = &cobra.Command{
	Use:     "search <pattern>",
	Short:   "Search across all repositories",
	GroupID: "cross",
	Long: `Search for a pattern across all repositories in the workspace.
Uses ripgrep if available, falls back to built-in grep.

In a git repository, ignored files are not searched, and neither is the inside of
a submodule: add its repository to repos.yaml to search it. A directory that git
does not manage is searched whole.

--jobs searches several repositories at once. Results are reported in
repos.yaml order regardless, so concurrency does not change the output. With
ripgrep installed the gain is smaller, since each search is already
multi-threaded.

--worktree searches worktrees instead of the workspace checkouts: those of the
selected repositories whose branch matches the glob, as listed by
'xr worktree list -b'. Each worktree is reported as <repo>@<branch>.

-g limits the files searched and may be repeated: a file has to match one of the
globs. A glob starting with ! excludes files instead, and wins over the others.
A glob without a / matches the file name at any depth, one with a / matches the
path from the repository root; * does not match a /. An exclusion that matches a
directory leaves out everything in it; vendor/ does so at any depth, /vendor only
at the root.

--rev searches the files of a commit, a branch or a tag instead of the ones on
disk, without checking it out. origin/HEAD is the default branch of each
repository, whatever it is called. origin is as of the last fetch: run
'xr exec -- git fetch origin' first for its current state. Symbolic links and
submodules are not searched, and a repository that does not have the revision is
reported as failed. The built-in engine always does this search, even with
ripgrep installed.

-l prints the files with matches instead of the matching lines. With --json they
are in data.files, with the number of matching lines of each, instead of
data.matches, and summary counts files instead of lines.

Examples:
  xr search TODO
  xr search -t go TODO
  xr search -r project-a -g "*.go" "pattern"
  xr search -g '*.go' -g '!*_test.go' "pattern"
  xr search -g '!vendor' "pattern"
  xr search -l "pattern"
  xr search -j 8 "pattern"
  xr search --worktree 'feat-x*' "pattern"
  xr search --rev origin/HEAD "pattern"
  xr search --json "pattern"`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := parallel.ValidateJobs(searchJobs); err != nil {
			return err
		}
		if cmd.Flags().Changed("rev") && strings.TrimSpace(searchRev) == "" {
			return errors.New("--rev needs a branch, a tag or a commit")
		}

		cfg, err := config.LoadCommand(rootCmd)
		if err != nil {
			return err
		}
		cfg = cfg.WithTags(searchTags)
		cfg, wsDir, repoFilter, err := resolveTargets(cmd.Context(), cfg, searchRepo, searchWorktree)
		if err != nil {
			return err
		}

		var searchedRepos []searchedRepo
		failed := 0
		opts := search.Options{
			Pattern:    args[0],
			Globs:      searchGlobs,
			IgnoreCase: searchIgnoreCase,
			Context:    searchContext,
			UseRegex:   searchRegex,
			Rev:        searchRev,
			RepoFilter: repoFilter,
			Jobs:       searchJobs,
			OnRepoSearched: func(repo string, d time.Duration, err error) {
				entry := searchedRepo{name: repo, took: d}
				if err != nil {
					failed++
					entry.err = err.Error()
					if !searchJSON {
						output.PrintWarning(fmt.Sprintf("searching %s: %v", repo, err))
					}
				}
				searchedRepos = append(searchedRepos, entry)
			},
		}

		matches, err := search.Search(cmd.Context(), cfg, wsDir, opts)
		if err != nil {
			return fmt.Errorf("search failed: %w", err)
		}
		repoCounts := make(map[string]int)
		for _, m := range matches {
			if !m.IsContext {
				repoCounts[m.Repo]++
			}
		}
		repoResults := searchRepoResults(searchedRepos, repoCounts)
		files := search.Files(matches)
		result := output.CommandResult{
			Command: "search",
			Summary: map[string]int{
				"matches": countMatches(matches),
				"lines":   len(matches),
			},
			Repos: repoResults,
			Data: map[string]any{
				"matches": matches,
			},
		}
		if searchFiles {
			result.Summary = map[string]int{"matches": countMatches(matches), "files": len(files)}
			result.Data = map[string]any{"files": files}
		}
		if searchJSON {
			if err := output.PrintJSON(result); err != nil {
				return err
			}
			return exitcode.FailedIf(cmd, failed)
		}

		if len(matches) == 0 {
			fmt.Println("No matches found.")
			return exitcode.FailedIf(cmd, failed)
		}

		currentRepo := ""
		if searchFiles {
			for _, f := range files {
				if f.Repo != currentRepo {
					output.PrintRepoHeader(f.Repo)
					currentRepo = f.Repo
				}
				output.PrintMatchFile(f.Repo, f.File)
			}
			fmt.Printf("\n%d file(s) found.\n", len(files))
			return exitcode.FailedIf(cmd, failed)
		}
		for _, m := range matches {
			if m.Repo != currentRepo {
				output.PrintRepoHeader(m.Repo)
				currentRepo = m.Repo
			}
			output.PrintMatchSimple(m.Repo, m.File, m.Line, m.Content, m.IsContext)
		}

		fmt.Printf("\n%d match(es) found.\n", countMatches(matches))
		return exitcode.FailedIf(cmd, failed)
	},
}

func countMatches(matches []search.Match) int {
	count := 0
	for _, m := range matches {
		if !m.IsContext {
			count++
		}
	}
	return count
}

func init() {
	rootCmd.AddCommand(searchCmd)
	searchCmd.Flags().StringArrayVarP(&searchGlobs, "glob", "g", nil, "limit to files matching this glob (e.g. '*.go'), or exclude them with a leading ! (repeatable)")
	searchCmd.Flags().BoolVarP(&searchFiles, "files-with-matches", "l", false, "print the files with matches instead of the lines")
	searchCmd.Flags().BoolVarP(&searchIgnoreCase, "ignore-case", "i", false, "case-insensitive search")
	searchCmd.Flags().IntVarP(&searchContext, "context", "C", 0, "lines of context around matches")
	searchCmd.Flags().BoolVarP(&searchRegex, "regex", "e", false, "treat pattern as regular expression")
	searchCmd.Flags().StringArrayVarP(&searchRepo, "repo", "r", nil, "limit search to specific repos")
	searchCmd.Flags().StringArrayVarP(&searchTags, "tag", "t", nil, "limit search to repos with any of these tags (repeatable)")
	searchCmd.Flags().BoolVar(&searchJSON, "json", false, "output in JSON format")
	searchCmd.Flags().IntVarP(&searchJobs, "jobs", "j", 1, "number of repositories to search concurrently")
	searchCmd.Flags().StringVar(&searchRev, "rev", "", "search the files of this branch, tag or commit instead of the working tree")
	searchCmd.MarkFlagsMutuallyExclusive("files-with-matches", "context")
	registerWorktreeFlag(searchCmd, &searchWorktree, "search")
	cobra.CheckErr(searchCmd.RegisterFlagCompletionFunc("repo", shellcomp.CompleteRepoNames))
	cobra.CheckErr(searchCmd.RegisterFlagCompletionFunc("tag", shellcomp.CompleteTags))
}

// searchedRepo is what the search reported for one repository.
type searchedRepo struct {
	name string
	took time.Duration
	err  string
}

// searchRepoResults lists every searched repository in the order given
// (configuration order), so a repository that was slow to search shows up even
// when it had no matches.
func searchRepoResults(searched []searchedRepo, matches map[string]int) []output.RepoResult {
	results := make([]output.RepoResult, 0, len(searched))
	for _, s := range searched {
		r := output.RepoResult{Name: s.name, DurationMS: output.Millis(s.took)}
		switch {
		case s.err != "":
			r.Status, r.Error = output.StatusFailed, s.err
		case matches[s.name] > 0:
			r.Status = "matched"
			r.Metrics = map[string]int{"matches": matches[s.name]}
		default:
			r.Status = "no_matches"
			r.Metrics = map[string]int{"matches": 0}
		}
		results = append(results, r)
	}
	return results
}
