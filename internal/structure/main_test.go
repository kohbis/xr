package structure

import (
	"os"
	"testing"

	"github.com/kohbis/xr/internal/git"
)

// TestMain keeps the helpers that run git directly off the repository this
// suite was started from (for example inside `git rebase -x` or a hook).
func TestMain(m *testing.M) {
	git.UnsetLocalEnv()
	os.Exit(m.Run())
}
