package repo

import (
	"fmt"
	"github.com/kohbis/xr/internal/config"

	"github.com/kohbis/xr/internal/interactive"
	"github.com/spf13/cobra"
)

// GitignoreCmd adds the workspace directory to .gitignore in the current workspace.
var GitignoreCmd = &cobra.Command{
	Use:   "gitignore",
	Short: "Update .gitignore",
	Long: `Add the workspace directory to the .gitignore next to repos.yaml.

Prompts for confirmation. Pass --yes to add the entry without prompting; with
--non-interactive (or no terminal on stdin) and no --yes the command fails
rather than leaving .gitignore untouched.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := config.LoadCommand(cmd)
		if err != nil {
			return err
		}

		ignoreWorkspace, err := interactive.ConfirmOrYes(cmd, "gitignore", fmt.Sprintf("Add %s to .gitignore", cfg.Workspace))
		if err != nil {
			return err
		}

		if err := newWorkspace(cfg).CreateGitignore(ignoreWorkspace); err != nil {
			return fmt.Errorf("creating .gitignore: %w", err)
		}

		return nil
	},
}
