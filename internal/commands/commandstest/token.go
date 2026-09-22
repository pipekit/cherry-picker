// Package commandstest provides test doubles for the commands package.
package commandstest

import (
	"context"
	"errors"
	"testing"

	"github.com/alan/cherry-picker/internal/commands"
)

// ErrNoLogin is the error StubNoToken makes the token source return.
var ErrNoLogin = errors.New("gh auth token: not logged in to any GitHub hosts (run `gh auth login`)")

// StubToken makes the commands package resolve token as the GitHub token for
// the rest of the test instead of shelling out to gh.
func StubToken(tb testing.TB, token string) {
	tb.Helper()
	tb.Cleanup(commands.SetGitHubTokenSource(func(context.Context) (string, error) { return token, nil }))
}

// StubNoToken makes token resolution fail with ErrNoLogin for the rest of the
// test, simulating a machine with no gh login.
func StubNoToken(tb testing.TB) {
	tb.Helper()
	tb.Cleanup(commands.SetGitHubTokenSource(func(context.Context) (string, error) { return "", ErrNoLogin }))
}
