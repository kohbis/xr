package search

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"regexp/syntax"
	"runtime"
	"strings"

	"github.com/kohbis/xr/internal/parallel"
)

// matcher is opts.Pattern as the builtin engine matches it. line decides
// whether one line matches, and is what results are built from. The rest are
// faster tests that never reject a line, or a file, that line matches, so
// checking them first changes no result:
//
//   - required is a literal that every match contains (the whole pattern for a
//     fixed string, "Error(" for `\w+Error\(`), searched for with a byte scan
//     before line is run at all. With fold, it is ASCII in lower case and
//     compared case-insensitively (see containsFold).
//   - without one, whole is the pattern over the content of a whole file, with
//     ^ and $ matching at line boundaries: a file it does not match has no
//     matching line.
//
// Go's regexp is several times slower than ripgrep's engine, so these keep it
// to the lines that can match.
type matcher struct {
	line     *regexp.Regexp
	required []byte
	fold     bool
	whole    *regexp.Regexp
}

// compileMatcher builds the matcher for opts.
func compileMatcher(opts Options) (*matcher, error) {
	patternStr := opts.Pattern
	if !opts.UseRegex {
		patternStr = regexp.QuoteMeta(patternStr)
	}
	flags := ""
	if opts.IgnoreCase {
		flags = "(?i)"
	}
	line, err := regexp.Compile(flags + patternStr)
	if err != nil {
		return nil, fmt.Errorf("invalid pattern: %w", err)
	}
	m := &matcher{line: line}

	parsed, err := syntax.Parse(flags+patternStr, syntax.Perl)
	if err != nil {
		return m, nil // compiled above, so not expected; check every line
	}
	if lit, fold := requiredLiteral(parsed.Simplify()); lit != "" {
		if fold {
			lit = strings.ToLower(lit)
		}
		m.required, m.fold = []byte(lit), fold
		return m, nil
	}
	// Over the whole content, a match on one line is a match too, provided ^
	// and $ match at line boundaries (?m); the rest of the syntax only ever
	// adds matches across lines, which are false positives.
	whole := "(?m)" + flags + patternStr
	if anchoredToText(whole) {
		return m, nil // \A, \z or (?-m) anchors: check every line
	}
	if m.whole, err = regexp.Compile(whole); err != nil {
		m.whole = nil
	}
	return m, nil
}

// requiredLiteral returns the longest literal found in every match of re, and
// whether it is matched case-insensitively, or "" when it finds none. A
// case-insensitive literal is only used when it is ASCII, where containsFold
// is exact.
func requiredLiteral(re *syntax.Regexp) (lit string, fold bool) {
	switch re.Op {
	case syntax.OpLiteral:
		lit, fold = string(re.Rune), re.Flags&syntax.FoldCase != 0
		if fold && !isASCII(lit) {
			return "", false
		}
		return lit, fold
	case syntax.OpCapture, syntax.OpPlus:
		return requiredLiteral(re.Sub[0])
	case syntax.OpRepeat:
		if re.Min >= 1 {
			return requiredLiteral(re.Sub[0])
		}
	case syntax.OpConcat:
		for _, sub := range re.Sub {
			if l, f := requiredLiteral(sub); len(l) > len(lit) {
				lit, fold = l, f
			}
		}
		return lit, fold
	}
	return "", false
}

// mayMatch reports whether s, a file or a line, can hold a match.
func (m *matcher) mayMatch(s []byte) bool {
	switch {
	case m.required != nil && m.fold:
		return containsFold(s, m.required)
	case m.required != nil:
		return bytes.Contains(s, m.required)
	case m.whole != nil:
		return m.whole.Match(s)
	}
	return true
}

// matches reports whether line matches.
func (m *matcher) matches(line []byte) bool {
	if m.required != nil && !m.mayMatch(line) {
		return false
	}
	return m.line.Match(line)
}

// containsFold reports whether s contains needle, an ASCII string in lower
// case, the way (?i) matches it: ASCII letters in either case, and also the
// two non-ASCII letters that fold onto ASCII ones, the Kelvin sign onto k and
// the long s onto s. Text holding either of those is let through.
func containsFold(s, needle []byte) bool {
	if bytes.ContainsAny(needle, "ks") && (bytes.Contains(s, kelvinSign) || bytes.Contains(s, longS)) {
		return true
	}
	return containsFoldASCII(s, needle)
}

var (
	kelvinSign = []byte("\u212a")
	longS      = []byte("\u017f")
)

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func lowerASCII(c byte) byte {
	if 'A' <= c && c <= 'Z' {
		return c + 'a' - 'A'
	}
	return c
}

// containsFoldASCII reports whether s contains needle, an ASCII string in
// lower case, with ASCII letters compared case-insensitively. It finds the
// candidates for the first byte with IndexByte, keeping the next position of
// each case so the scan stays linear.
func containsFoldASCII(s, needle []byte) bool {
	if len(needle) == 0 {
		return true
	}
	lo := needle[0]
	up := lo
	if 'a' <= lo && lo <= 'z' {
		up = lo - ('a' - 'A')
	}
	nextLo, nextUp := -1, -1
	for pos := 0; pos+len(needle) <= len(s); {
		if nextLo < pos {
			if nextLo = bytes.IndexByte(s[pos:], lo); nextLo >= 0 {
				nextLo += pos
			} else {
				nextLo = len(s)
			}
		}
		if up != lo && nextUp < pos {
			if nextUp = bytes.IndexByte(s[pos:], up); nextUp >= 0 {
				nextUp += pos
			} else {
				nextUp = len(s)
			}
		}
		i := nextLo
		if up != lo && nextUp < i {
			i = nextUp
		}
		if i+len(needle) > len(s) {
			return false
		}
		matched := true
		for j := 1; j < len(needle); j++ {
			if lowerASCII(s[i+j]) != needle[j] {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
		pos = i + 1
	}
	return false
}

// anchoredToText reports whether pattern holds an anchor to the start or end
// of the text, which matches at the edges of a line but only at the edges of
// a whole file, so a whole-file test could miss a line that matches.
func anchoredToText(pattern string) bool {
	re, err := syntax.Parse(pattern, syntax.Perl)
	if err != nil {
		return true
	}
	var walk func(*syntax.Regexp) bool
	walk = func(re *syntax.Regexp) bool {
		if re.Op == syntax.OpBeginText || re.Op == syntax.OpEndText {
			return true
		}
		for _, sub := range re.Sub {
			if walk(sub) {
				return true
			}
		}
		return false
	}
	return walk(re)
}

// builtinWorkers is how many files of one repository the builtin engine reads
// and searches at once, like ripgrep's threads.
var builtinWorkers = runtime.GOMAXPROCS(0)

func searchBuiltin(repoName, repoPath string, files []string, opts Options) ([]Match, error) {
	m, err := compileMatcher(opts)
	if err != nil {
		return nil, err
	}

	perFile := parallel.Results(len(files), builtinWorkers, func(i int) []Match {
		rel := files[i]
		fileMatches, err := searchFile(repoName, rel, filepath.Join(repoPath, filepath.FromSlash(rel)), m, opts.Context)
		if err != nil {
			return nil // unreadable: skipped, as before
		}
		return fileMatches
	})
	var matches []Match
	for _, fm := range perFile {
		matches = append(matches, fm...)
	}
	return matches, nil
}

func searchFile(repoName, rel, filePath string, m *matcher, contextLines int) ([]Match, error) {
	content, err := os.ReadFile(filePath)
	if err != nil {
		return nil, err
	}
	return searchContent(repoName, rel, content, m, contextLines), nil
}

// searchContent returns the matches in the content of one file, along with the
// requested context lines. Binary files are skipped, matching what ripgrep
// reports for them.
func searchContent(repoName, rel string, content []byte, m *matcher, contextLines int) []Match {
	if isBinary(content) || !m.mayMatch(content) {
		return nil
	}

	// Lines are slices of content; only the ones reported become strings.
	content = bytes.TrimSuffix(content, []byte("\n"))
	if len(content) == 0 {
		return nil
	}
	lines := bytes.Split(content, []byte("\n"))

	var matches []Match
	emitted := -1 // the last line already reported
	for i, line := range lines {
		if !m.matches(line) {
			continue
		}
		start := max(emitted+1, i-contextLines)
		end := min(len(lines)-1, i+contextLines)
		for j := start; j <= end; j++ {
			matches = append(matches, Match{
				Repo:    repoName,
				File:    rel,
				Line:    j + 1,
				Content: string(lines[j]),
				// Another match can fall inside the context of this one.
				IsContext: j != i && !m.matches(lines[j]),
			})
		}
		emitted = max(emitted, end)
	}
	return matches
}
