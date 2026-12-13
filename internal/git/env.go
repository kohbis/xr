package git

import (
	"os"
	"strings"
)

// localEnvVars are git's repository-local environment variables: the output of
// `git rev-parse --local-env-vars` (which git unsets itself when it enters a
// submodule), minus the variables that pass configuration. GIT_CONFIG_COUNT,
// GIT_CONFIG_KEY_<n>, GIT_CONFIG_VALUE_<n> and GIT_CONFIG_PARAMETERS are
// kept, as git keeps them for other repositories: CI uses them for insteadOf,
// http.extraHeader and safe.directory. GIT_INTERNAL_SUPER_PREFIX is added for
// older git builds.
var localEnvVars = []string{
	"GIT_ALTERNATE_OBJECT_DIRECTORIES",
	"GIT_CONFIG",
	"GIT_OBJECT_DIRECTORY",
	"GIT_DIR",
	"GIT_WORK_TREE",
	"GIT_IMPLICIT_WORK_TREE",
	"GIT_GRAFT_FILE",
	"GIT_INDEX_FILE",
	"GIT_NO_REPLACE_OBJECTS",
	"GIT_REPLACE_REF_BASE",
	"GIT_PREFIX",
	"GIT_INTERNAL_SUPER_PREFIX",
	"GIT_SHALLOW_FILE",
	"GIT_COMMON_DIR",
}

func isLocalEnv(name string) bool {
	for _, v := range localEnvVars {
		if name == v {
			return true
		}
	}
	return false
}

// UnsetLocalEnv removes git's repository-local variables from this process's
// environment, so every subprocess inherits without them. Inside a git hook or
// `git rebase -x` they name one repository (GIT_DIR and friends); a git run in
// another repository would otherwise operate on that one. The CLI calls it
// once at startup, and test packages that run git directly call it from
// TestMain.
func UnsetLocalEnv() {
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if isLocalEnv(name) {
			_ = os.Unsetenv(name)
		}
	}
}
