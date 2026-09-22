package commands

import (
	"context"
	"errors"
	"os"
	"testing"
)

func writeExecutable(path, content string) error {
	return os.WriteFile(path, []byte(content), 0o755)
}

// stubToken replaces GitHubToken for the test; an empty token simulates a
// machine with no gh login. (commandstest can't be used here: import cycle.)
func stubToken(t *testing.T, token string) {
	t.Helper()
	t.Cleanup(SetGitHubTokenSource(func(context.Context) (string, error) {
		if token == "" {
			return "", errors.New("not logged in")
		}
		return token, nil
	}))
}
