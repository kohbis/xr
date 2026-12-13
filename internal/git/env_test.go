package git

import "testing"

func TestIsLocalEnv(t *testing.T) {
	t.Parallel()

	tests := map[string]bool{
		"GIT_DIR":               true,
		"GIT_WORK_TREE":         true,
		"GIT_INDEX_FILE":        true,
		"GIT_COMMON_DIR":        true,
		"GIT_CONFIG":            true,
		"GIT_CONFIG_COUNT":      false,
		"GIT_CONFIG_KEY_0":      false,
		"GIT_CONFIG_VALUE_0":    false,
		"GIT_CONFIG_PARAMETERS": false,
		"GIT_AUTHOR_NAME":       false,
		"GIT_DIR_SUFFIX":        false,
		"PATH":                  false,
	}
	for name, want := range tests {
		if got := isLocalEnv(name); got != want {
			t.Errorf("isLocalEnv(%q) = %v, want %v", name, got, want)
		}
	}
}
