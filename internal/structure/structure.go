package structure

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/kohbis/xr/internal/git"
)

var depFiles = map[string]string{
	"go.mod":           "Go",
	"go.sum":           "Go",
	"package.json":     "Node.js",
	"Cargo.toml":       "Rust",
	"requirements.txt": "Python",
	"pyproject.toml":   "Python",
	"pom.xml":          "Java",
	"build.gradle":     "Java",
	"Gemfile":          "Ruby",
	"composer.json":    "PHP",
}

type RepoInfo struct {
	LastUpdated time.Time
	Children    []*Node
	Name        string
	Path        string
	Language    string
	Branch      string
	Commit      string
	Dirty       bool
	FileCount   int
}

type Node struct {
	Children []*Node
	Name     string
	IsDir    bool
	IsDep    bool
}

type gitIgnoreChecker struct {
	root  string
	cache map[string]bool
}

func newGitIgnoreChecker(root string) *gitIgnoreChecker {
	if _, err := os.Stat(filepath.Join(root, ".gitignore")); err != nil {
		return nil
	}
	return &gitIgnoreChecker{
		root:  root,
		cache: make(map[string]bool),
	}
}

func (c *gitIgnoreChecker) isIgnored(ctx context.Context, relPath string, isDir bool) bool {
	if c == nil {
		return false
	}

	key := relPath
	if isDir {
		key += "/"
	}

	if v, ok := c.cache[key]; ok {
		return v
	}

	ignored, err := git.CheckIgnore(ctx, c.root, key)
	if err != nil {
		ignored = false
	}
	c.cache[key] = ignored
	return ignored
}

func AnalyzeRepo(ctx context.Context, name, repoPath string, maxDepth int) (*RepoInfo, error) {
	info := &RepoInfo{
		Name: name,
		Path: repoPath,
	}

	root := &Node{Name: name, IsDir: true}
	var lastMod time.Time
	fileCount := 0
	language := ""

	branch, commit, dirty := gitSummary(ctx, repoPath)

	ignore := newGitIgnoreChecker(repoPath)
	err := walkDir(ctx, repoPath, root, repoPath, ignore, 0, maxDepth, &fileCount, &lastMod, &language)
	if err != nil {
		return nil, err
	}

	info.FileCount = fileCount
	info.LastUpdated = lastMod
	info.Language = language
	info.Branch = branch
	info.Commit = commit
	info.Dirty = dirty
	info.Children = root.Children

	return info, nil
}

func gitSummary(ctx context.Context, repoPath string) (branch string, commit string, dirty bool) {
	// If this isn't a git repo, just return empty metadata.
	if _, err := os.Stat(filepath.Join(repoPath, ".git")); err != nil {
		return "", "", false
	}

	branch, _ = git.CurrentBranch(ctx, repoPath)
	commit, _ = git.ShortCommit(ctx, repoPath)
	dirty, _ = git.IsDirty(ctx, repoPath)
	return branch, commit, dirty
}

func walkDir(ctx context.Context, dirPath string, node *Node, rootPath string, ignore *gitIgnoreChecker, depth, maxDepth int, fileCount *int, lastMod *time.Time, language *string) error {
	if maxDepth > 0 && depth >= maxDepth {
		return nil
	}

	entries, err := os.ReadDir(dirPath)
	if err != nil {
		return err
	}

	// Sort: dirs first, then files
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsDir() != entries[j].IsDir() {
			return entries[i].IsDir()
		}
		return entries[i].Name() < entries[j].Name()
	})

	for _, entry := range entries {
		name := entry.Name()

		if strings.HasPrefix(name, ".") {
			continue
		}

		rel, err := filepath.Rel(rootPath, filepath.Join(dirPath, name))
		if err == nil && ignore.isIgnored(ctx, rel, entry.IsDir()) {
			continue
		}

		childPath := filepath.Join(dirPath, name)
		isDep := false

		if lang, ok := depFiles[name]; ok {
			isDep = true
			if *language == "" {
				*language = lang
			}
		}

		child := &Node{
			Name:  name,
			IsDir: entry.IsDir(),
			IsDep: isDep,
		}

		if entry.IsDir() {
			if err := walkDir(ctx, childPath, child, rootPath, ignore, depth+1, maxDepth, fileCount, lastMod, language); err != nil {
				continue
			}
		} else {
			*fileCount++
			info, err := entry.Info()
			if err == nil && info.ModTime().After(*lastMod) {
				*lastMod = info.ModTime()
			}
		}

		node.Children = append(node.Children, child)
	}

	return nil
}

// Render returns the tree view of info: a header line with the repository
// name, detected language and git summary, followed by its children drawn
// with box-drawing connectors. The result ends with a newline.
func Render(info *RepoInfo) string {
	var b strings.Builder
	b.WriteString(info.Name)
	if info.Language != "" {
		fmt.Fprintf(&b, " [%s]", info.Language)
	}

	meta := []string{}
	if info.Branch != "" {
		meta = append(meta, info.Branch)
	}
	if info.Commit != "" {
		meta = append(meta, info.Commit)
	}
	if info.Dirty {
		meta = append(meta, "dirty")
	}
	if len(meta) > 0 {
		fmt.Fprintf(&b, " (%s)", strings.Join(meta, " "))
	}
	b.WriteString("\n")

	renderNodes(&b, info.Children, "")
	return b.String()
}

func renderNodes(b *strings.Builder, nodes []*Node, prefix string) {
	for i, node := range nodes {
		isLast := i == len(nodes)-1
		connector := "├── "
		childPrefix := prefix + "│   "
		if isLast {
			connector = "└── "
			childPrefix = prefix + "    "
		}
		fmt.Fprintf(b, "%s%s%s\n", prefix, connector, node.Name)

		if node.IsDir && len(node.Children) > 0 {
			renderNodes(b, node.Children, childPrefix)
		}
	}
}
