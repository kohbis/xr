package git

import (
	"os"
	"testing"
)

// TestMain keeps the helpers that run git directly off the repository this
// suite was started from (for example inside `git rebase -x` or a hook).
func TestMain(m *testing.M) {
	UnsetLocalEnv()
	os.Exit(m.Run())
}
