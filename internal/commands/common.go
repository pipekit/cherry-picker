package commands

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/alan/cherry-picker/cmd"
	"github.com/alan/cherry-picker/internal/github"
)

// gitHubToken resolves the token used for GitHub API calls. It defaults to
// the gh CLI's stored login (gh auth token); tests swap it out through
// SetGitHubTokenSource (see commandstest.StubToken).
var gitHubToken = ghAuthToken

// SetGitHubTokenSource replaces how the GitHub token is resolved and returns a
// function that restores the previous source. It exists for tests.
func SetGitHubTokenSource(fn func(context.Context) (string, error)) func() {
	prev := gitHubToken
	gitHubToken = fn
	return func() { gitHubToken = prev }
}

// tokenEnvVars are the variables gh itself would honour in preference to its
// stored login. They are stripped so the tool always uses the gh login and an
// environment token can neither override it nor act as a fallback.
var tokenEnvVars = []string{"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN"}

// ghAuthToken asks the gh CLI for the token of its active login.
func ghAuthToken(ctx context.Context) (string, error) {
	c := exec.CommandContext(ctx, "gh", "auth", "token")
	c.Env = envWithout(os.Environ(), tokenEnvVars)
	var stderr bytes.Buffer
	c.Stderr = &stderr
	out, err := c.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("gh auth token: %s (run `gh auth login`)", msg)
	}
	token := strings.TrimSpace(string(out))
	if token == "" {
		return "", fmt.Errorf("gh auth token returned no token (run `gh auth login`)")
	}
	return token, nil
}

// envWithout returns env with every variable named in names removed.
func envWithout(env []string, names []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if !slices.Contains(names, name) {
			out = append(out, kv)
		}
	}
	return out
}

// InitializeGitHubClient creates a GitHub client authenticated with the gh
// login and scoped to the configured repository.
func InitializeGitHubClient(ctx context.Context, config *cmd.Config) (*github.Client, context.Context, error) {
	token, err := gitHubToken(ctx)
	if err != nil {
		return nil, nil, err
	}

	client := github.NewClient(ctx, token).WithRepository(config.Org, config.Repo)

	return client, ctx, nil
}
