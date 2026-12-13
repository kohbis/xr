package cmd

import (
	"fmt"
	"github.com/kohbis/xr/internal/config"
	"os"
	"path/filepath"

	"github.com/kohbis/xr/internal/output"
	"github.com/kohbis/xr/internal/shellcomp"
	"github.com/kohbis/xr/internal/structure"
	"github.com/spf13/cobra"
)

var (
	treeDepth int
)

var treeCmd = &cobra.Command{
	Use:               "tree [repo]",
	Short:             "Show repository structure",
	GroupID:           "cross",
	Long:              `Display the directory structure of repositories in the workspace.`,
	Args:              cobra.MaximumNArgs(1),
	ValidArgsFunction: shellcomp.CompleteRepoNames,
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := config.LoadCommand(rootCmd)
		if err != nil {
			return err
		}

		wsDir, err := cfg.WorkspaceDir()
		if err != nil {
			return err
		}

		for _, repo := range cfg.Repositories {
			if len(args) > 0 && args[0] != repo.Name {
				continue
			}

			repoPath := filepath.Join(wsDir, repo.Path)
			if _, err := os.Stat(repoPath); os.IsNotExist(err) {
				output.PrintWarning(fmt.Sprintf("repo %s not found at %s (run 'xr repo sync --clone-missing' or 'xr init' first)", repo.Name, repoPath))
				continue
			}

			info, err := structure.AnalyzeRepo(cmd.Context(), repo.Name, repoPath, treeDepth)
			if err != nil {
				output.PrintWarning(fmt.Sprintf("analyzing %s: %v", repo.Name, err))
				continue
			}

			fmt.Println()
			fmt.Print(structure.Render(info))
		}

		return nil
	},
}

func init() {
	rootCmd.AddCommand(treeCmd)
	treeCmd.Flags().IntVar(&treeDepth, "depth", 1, "maximum depth to display (0 = unlimited)")
}
