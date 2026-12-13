package repo

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/kohbis/xr/internal/config"
	"github.com/kohbis/xr/internal/interactive"
	"github.com/spf13/cobra"
)

var (
	addSource   string
	addProtocol string
	addBranch   string
	addPath     string
	addType     string
)

var addCmd = &cobra.Command{
	Use:   "add [name]",
	Short: "Add a repository to the workspace",
	Long: `Add a new repository to repos.yaml and set it up in the workspace.
The repository type is inferred from the source unless --type is specified:
  - Local path (starts with / or ~) → symlink
  - Remote URL                      → clone

--source also accepts org/repo for a GitHub repository, cloned over ssh unless
--protocol https is given. With a full URL, --protocol is optional and must
match the URL's protocol.

If a repository with the same name or path already exists, an error is returned.`,
	Args: cobra.RangeArgs(0, 1),
	RunE: func(cmd *cobra.Command, args []string) error {
		shouldPrompt, err := interactive.ShouldPrompt(cmd)
		if err != nil {
			return err
		}

		reader := bufio.NewReader(os.Stdin)
		name := ""
		if len(args) > 0 {
			name = args[0]
		}

		// Collect required values first; decide repo name last.
		resolvedSource, err := resolveSource(addSource, addProtocol, shouldPrompt, reader)
		if err != nil {
			return err
		}
		addSource = resolvedSource

		// If name is omitted, infer it from the source (URL or local path).
		// Fallback to prompting only when inference fails and we have a TTY.
		if strings.TrimSpace(name) == "" {
			name = inferNameFromSource(addSource)
			if strings.TrimSpace(name) == "" {
				if !shouldPrompt {
					return fmt.Errorf("missing required value(s): name (argument; could not infer from --source)")
				}
				name = promptRequired(reader, "Repository name", "")
			}
		}

		if strings.TrimSpace(addPath) == "" {
			addPath = name
		}
		if strings.TrimSpace(addPath) == "" && shouldPrompt {
			addPath = promptOptional(reader, "Path within workspace", name)
		}
		if strings.TrimSpace(addType) == "" && shouldPrompt {
			addType = promptRepoTypeInteractive(reader)
		}
		if strings.TrimSpace(addBranch) == "" && shouldPrompt {
			addBranch = promptOptional(reader, "Branch (optional)", "")
		}

		cfg, err := config.LoadCommand(cmd)
		if err != nil {
			return err
		}
		cfgPath := config.CommandPath(cmd)

		repoPath := addPath

		repo := config.Repository{
			Name:   name,
			Source: addSource,
			Branch: addBranch,
			Path:   repoPath,
		}

		if addType != "" {
			switch strings.ToLower(strings.TrimSpace(addType)) {
			case "symlink", "clone":
				repo.Type = config.RepoType(strings.ToLower(strings.TrimSpace(addType)))
			case "git":
				return fmt.Errorf("--type git is no longer supported (use clone)")
			default:
				return fmt.Errorf("--type must be one of: symlink, clone (or omit for auto)")
			}
		}

		// Check for duplicates by name or path
		for _, existing := range cfg.Repositories {
			nameMatch := existing.Name == repo.Name
			pathMatch := existing.Path == repo.Path
			if !nameMatch && !pathMatch {
				continue
			}

			if nameMatch {
				return fmt.Errorf("repository name %q already exists in %s", repo.Name, cfgPath)
			}
			return fmt.Errorf("repository path %q already exists in %s", repo.Path, cfgPath)
		}

		cfg.Repositories = append(cfg.Repositories, repo)
		if err := config.Save(cfgPath, cfg); err != nil {
			return fmt.Errorf("saving config: %w", err)
		}
		fmt.Printf("Added %q to %s.\n", name, cfgPath)

		return setupRepo(cmd.Context(), cfg, repo)
	},
}

func promptRepoTypeInteractive(reader *bufio.Reader) string {
	i, err := promptSelect(reader, "Type", []string{"auto", "symlink", "clone"}, 10, false)
	if err != nil {
		return ""
	}
	switch i {
	case 0:
		return ""
	case 1:
		return "symlink"
	case 2:
		return "clone"
	default:
		return ""
	}
}

func setupRepo(ctx context.Context, cfg *config.Config, repo config.Repository) error {
	// Reload config to apply type inference and validation
	reloadedCfg, err := reloadConfigFromMemory(cfg)
	if err != nil {
		return fmt.Errorf("validating config: %w", err)
	}

	// Find the repo with inferred type
	var resolved config.Repository
	for _, r := range reloadedCfg.Repositories {
		if r.Name == repo.Name {
			resolved = r
			break
		}
	}

	if err := newWorkspace(reloadedCfg).Add(ctx, resolved); err != nil {
		return fmt.Errorf("setting up repo: %w", err)
	}

	return nil
}

// reloadConfigFromMemory marshals and re-parses the config to apply
// type inference and validation that Load() performs.
func reloadConfigFromMemory(cfg *config.Config) (*config.Config, error) {
	return config.Reload(cfg)
}

func init() {
	addCmd.Flags().StringVarP(&addSource, "source", "s", "", "source URL or local path (required)")
	addCmd.Flags().StringVar(&addProtocol, "protocol", "", "clone protocol for an org/repo source: ssh (default) or https; with a full URL it must match")
	addCmd.Flags().StringVarP(&addBranch, "branch", "b", "", "branch name")
	addCmd.Flags().StringVarP(&addPath, "path", "p", "", "relative path within workspace (default: name)")
	addCmd.Flags().StringVarP(&addType, "type", "t", "", "repository type: symlink or clone (auto-detected if omitted)")
}
