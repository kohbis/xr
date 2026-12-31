package git

import (
	"context"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

const (
	StatusClean = " "
)

const (
	statusModified  = "*"
	statusStaged    = "+"
	statusNoHead    = "#"
	statusStash     = "$"
	statusUntracked = "%"
)

type Snapshot struct {
	CurrentBranch string
	Status        string
}

// IsDirty reports whether the worktree at repoPath has modified, staged or
// untracked (not ignored) files.
func IsDirty(ctx context.Context, repoPath string) (bool, error) {
	out, err := RunOutput(ctx, repoPath, "status", "--porcelain=v2", "-z")
	if err != nil {
		return false, err
	}
	flags := parseStatusV2(out).flags
	return flags.hasModified || flags.hasStaged || flags.hasUntracked, nil
}

type worktreeFlags struct {
	hasStaged    bool
	hasUntracked bool
	hasModified  bool
}

// Inspect returns the current branch of the worktree at repoPath and its
// __git_ps1-style status marker. Everything comes from one `git status`: the
// marker is read for every repository and worktree a listing shows, so one
// process per repository instead of one per question is what keeps
// `xr repo list` and `xr worktree list` fast.
func Inspect(ctx context.Context, repoPath string) (*Snapshot, error) {
	if _, err := os.Stat(repoPath); err != nil {
		return nil, err
	}
	// --ahead-behind: status.aheadBehind=false would otherwise drop the counts.
	out, err := RunOutput(ctx, repoPath, "status", "--porcelain=v2", "--branch", "--show-stash", "--ahead-behind", "-z")
	if err != nil {
		return nil, err
	}
	st := parseStatusV2(out)

	// git before 2.35 accepts --show-stash but leaves the line out of v2
	// output, so there no line does not mean no stash.
	if !st.hasStash && !porcelainShowsStash(ctx) {
		if st.hasStash, err = gitHasStash(ctx, repoPath); err != nil {
			return nil, err
		}
	}

	status := composeStatus(st.flags, st.hasHead, st.hasStash, st.upstreamMark)
	if status == "" {
		status = StatusClean
	}
	return &Snapshot{
		CurrentBranch: st.branch,
		Status:        status,
	}, nil
}

func composeStatus(flags worktreeFlags, hasHead bool, hasStash bool, upstreamMark string) string {
	status := ""
	if flags.hasModified {
		status += statusModified
	}
	if flags.hasStaged {
		status += statusStaged
	} else if !hasHead {
		status += statusNoHead
	}
	if hasStash {
		status += statusStash
	}
	if flags.hasUntracked {
		status += statusUntracked
	}
	status += upstreamMark
	return status
}

// statusV2 is what Inspect reads from `git status --porcelain=v2 --branch
// --show-stash -z`.
type statusV2 struct {
	flags        worktreeFlags
	branch       string // "(detached)" when HEAD is detached
	hasHead      bool
	hasStash     bool
	upstreamMark string // "", "=", ">", "<" or "<>"
}

// parseStatusV2 parses NUL-terminated porcelain v2 output. Headers are read
// only when present: without --branch the result has no branch, and its
// hasHead is left false.
func parseStatusV2(out []byte) statusV2 {
	var st statusV2
	records := strings.Split(string(out), "\x00")
	for i := 0; i < len(records); i++ {
		rec := records[i]
		switch {
		case strings.HasPrefix(rec, "# "):
			parseStatusHeader(&st, rec[2:])
		case strings.HasPrefix(rec, "1 "), strings.HasPrefix(rec, "u "):
			parseStatusXY(&st.flags, rec)
		case strings.HasPrefix(rec, "2 "):
			parseStatusXY(&st.flags, rec)
			i++ // a rename or copy is followed by its original path
		case strings.HasPrefix(rec, "? "):
			st.flags.hasUntracked = true
		}
	}
	return st
}

func parseStatusHeader(st *statusV2, header string) {
	key, value, _ := strings.Cut(header, " ")
	switch key {
	case "branch.oid":
		st.hasHead = value != "(initial)"
	case "branch.head":
		st.branch = value
	case "branch.ab":
		// "+<ahead> -<behind>"; only present when the upstream exists.
		ahead, behind, ok := strings.Cut(value, " ")
		if !ok {
			return
		}
		isAhead := ahead != "+0"
		isBehind := behind != "-0"
		switch {
		case isAhead && isBehind:
			st.upstreamMark = "<>"
		case isAhead:
			st.upstreamMark = ">"
		case isBehind:
			st.upstreamMark = "<"
		default:
			st.upstreamMark = "="
		}
	case "stash":
		n, err := strconv.Atoi(value)
		st.hasStash = err == nil && n > 0
	}
}

// parseStatusXY reads the XY field of a changed ("1", "2") or unmerged ("u")
// entry, where "." means unchanged on that side.
func parseStatusXY(flags *worktreeFlags, rec string) {
	if len(rec) < 4 {
		return
	}
	if rec[2] != '.' {
		flags.hasStaged = true
	}
	if rec[3] != '.' {
		flags.hasModified = true
	}
}

var (
	showsStashOnce sync.Once
	showsStash     bool
)

// porcelainShowsStash reports whether the installed git prints the stash
// count in porcelain v2 output (git 2.35 and later). It runs `git version`
// once per process, and only when some repository has no stash line.
func porcelainShowsStash(ctx context.Context) bool {
	showsStashOnce.Do(func() {
		out, err := RunOutput(ctx, "", "version")
		if err != nil {
			return
		}
		showsStash = gitVersionAtLeast(string(out), 2, 35)
	})
	return showsStash
}

var gitVersionPattern = regexp.MustCompile(`(\d+)\.(\d+)`)

// gitVersionAtLeast reports whether `git version` output names a version of at
// least major.minor. Output it cannot read counts as older.
func gitVersionAtLeast(out string, major, minor int) bool {
	m := gitVersionPattern.FindStringSubmatch(out)
	if m == nil {
		return false
	}
	gotMajor, _ := strconv.Atoi(m[1])
	gotMinor, _ := strconv.Atoi(m[2])
	return gotMajor > major || (gotMajor == major && gotMinor >= minor)
}
