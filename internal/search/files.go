package search

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kohbis/xr/internal/git"
)

// binarySniffLen is how much of a file is inspected for a NUL byte before it is
// treated as binary. ripgrep uses a comparable prefix scan.
const binarySniffLen = 8000

// listFiles returns the paths, relative to repoPath and slash-separated, that a
// search should cover, filtered by globs (see matchGlobs) and sorted.
//
// The file set comes from git (tracked files plus untracked files that are not
// ignored), so ignored build output and dependency trees never take part in a
// search. Outside a git repository it falls back to walking the directory,
// skipping .git. Paths git lists that are not files on disk are left out: a
// submodule or a link to a directory, which ripgrep would descend into and the
// builtin engine would not, and a deleted file, which ripgrep fails on. Both
// search engines are handed this same list, which is what keeps results
// identical whether or not ripgrep is installed.
func listFiles(ctx context.Context, repoPath string, globs []string) ([]string, error) {
	files, err := git.ListFiles(ctx, repoPath)
	if err != nil {
		files, err = walkFiles(repoPath)
		if err != nil {
			return nil, err
		}
	}

	kept := files[:0]
	for _, rel := range files {
		ok, err := matchGlobs(globs, rel)
		if err != nil {
			return nil, err
		}
		if ok && isFile(filepath.Join(repoPath, filepath.FromSlash(rel))) {
			kept = append(kept, rel)
		}
	}
	slices.Sort(kept)
	return kept, nil
}

// isFile reports whether p is a regular file or a link to one.
func isFile(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.Mode().IsRegular()
}

// walkFiles lists the regular files under root, relative and slash-separated,
// for directories that git does not manage.
func walkFiles(root string) ([]string, error) {
	var files []string
	err := filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() {
			if info.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return nil
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	return files, err
}

// matchGlobs reports whether rel is selected by globs. A glob starting with "!"
// excludes the files it matches, and wins over any other glob whatever the
// order. The rest select: a file has to match one of them, or none when there
// are only exclusions. Every glob is checked, so a malformed one is an error
// even after another has settled the answer.
func matchGlobs(globs []string, rel string) (bool, error) {
	selecting, selected, excluded := false, false, false
	for _, glob := range globs {
		if pattern, exclude := strings.CutPrefix(glob, "!"); exclude {
			ok, err := matchExclusion(pattern, rel)
			if err != nil {
				return false, fmt.Errorf("invalid glob %q: %w", glob, err)
			}
			excluded = excluded || ok
			continue
		}
		ok, err := matchGlob(glob, rel)
		if err != nil {
			return false, fmt.Errorf("invalid glob %q: %w", glob, err)
		}
		selecting = true
		selected = selected || ok
	}
	return !excluded && (selected || !selecting), nil
}

// matchExclusion reports whether glob, given without its "!", matches rel or a
// directory above it: excluding a directory excludes what is in it, as in
// .gitignore. A trailing "/" matches directories only, and a leading one
// anchors the glob to the root. "dir/**" is everything below dir.
func matchExclusion(glob, rel string) (bool, error) {
	glob, dirOnly := strings.CutSuffix(glob, "/")
	if dir, ok := strings.CutSuffix(glob, "/**"); ok {
		glob = dir
		if !strings.HasPrefix(dir, "**/") {
			glob = dir + "/*" // still anchored to the root
		}
	}
	glob, anchored := strings.CutPrefix(glob, "/")
	if glob == "" {
		return false, errors.New("nothing to exclude")
	}
	match := matchGlob
	if anchored {
		match = path.Match
	}
	p := rel
	if dirOnly {
		p = path.Dir(p)
	}
	for ; p != "."; p = path.Dir(p) {
		if ok, err := match(glob, p); ok || err != nil {
			return ok, err
		}
	}
	return false, nil
}

// matchGlob reports whether the slash-separated path rel satisfies glob, using
// the rule ripgrep and .gitignore share: a pattern without a separator matches
// the file name at any depth ("*.go"), while a pattern containing one matches
// the whole relative path ("cmd/*.go"). A leading "**/" is redundant under that
// rule and is dropped. An empty glob matches everything.
func matchGlob(glob, rel string) (bool, error) {
	if glob == "" {
		return true, nil
	}
	glob = strings.TrimPrefix(glob, "**/")
	if !strings.Contains(glob, "/") {
		return path.Match(glob, path.Base(rel))
	}
	return path.Match(glob, rel)
}

// isBinary reports whether data looks like binary content, i.e. it contains a
// NUL byte in the inspected prefix. Binary files are left out of results by
// both engines: ripgrep reports them as a note rather than as matching lines,
// so skipping them keeps the two in step.
func isBinary(data []byte) bool {
	if len(data) > binarySniffLen {
		data = data[:binarySniffLen]
	}
	return bytes.IndexByte(data, 0) >= 0
}
