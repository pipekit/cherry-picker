package commands

import (
	"context"
	"errors"
	"os/exec"
	"testing"

	"github.com/alan/cherry-picker/cmd"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInitializeGitHubClient(t *testing.T) {
	errNoLogin := errors.New("not logged in")
	tests := []struct {
		name    string
		token   string
		config  *cmd.Config
		wantErr error
	}{
		{
			name:  "successful initialization",
			token: "test-token",
			config: &cmd.Config{
				Org:  "testorg",
				Repo: "testrepo",
			},
		},
		{
			name:    "no gh login",
			wantErr: errNoLogin,
			config: &cmd.Config{
				Org:  "testorg",
				Repo: "testrepo",
			},
		},
		{
			name:  "empty org and repo",
			token: "test-token",
			config: &cmd.Config{
				Org:  "",
				Repo: "",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Cleanup(SetGitHubTokenSource(func(context.Context) (string, error) { return tt.token, tt.wantErr }))

			client, ctx, err := InitializeGitHubClient(t.Context(), tt.config)

			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
				assert.Nil(t, client)
				assert.Nil(t, ctx)
			} else {
				require.NoError(t, err)
				assert.NotNil(t, client)
				assert.NotNil(t, ctx)
			}
		})
	}
}

func TestEnvWithout(t *testing.T) {
	env := []string{"HOME=/home/x", "GITHUB_TOKEN=secret", "GH_TOKEN=secret2", "PATH=/bin", "GITHUB_TOKEN_OTHER=keep"}
	got := envWithout(env, tokenEnvVars)
	assert.Equal(t, []string{"HOME=/home/x", "PATH=/bin", "GITHUB_TOKEN_OTHER=keep"}, got)
}

func TestGhAuthToken(t *testing.T) {
	// Point PATH at a fake gh so the test never touches the real login.
	bash, err := exec.LookPath("bash")
	require.NoError(t, err)
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("GITHUB_TOKEN", "env-token-must-be-ignored")

	writeGh := func(script string) {
		t.Helper()
		require.NoError(t, writeExecutable(dir+"/gh", "#!"+bash+"\n"+script))
	}

	t.Run("returns trimmed token and ignores env tokens", func(t *testing.T) {
		writeGh(`if [ -n "$GITHUB_TOKEN$GH_TOKEN" ]; then echo "env leaked" >&2; exit 1; fi; echo "  gho_abc  "`)
		tok, err := ghAuthToken(t.Context())
		require.NoError(t, err)
		assert.Equal(t, "gho_abc", tok)
	})

	t.Run("reports gh stderr on failure", func(t *testing.T) {
		writeGh(`echo "no oauth token found" >&2; exit 1`)
		_, err := ghAuthToken(t.Context())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no oauth token found")
		assert.Contains(t, err.Error(), "gh auth login")
	})

	t.Run("rejects empty output", func(t *testing.T) {
		writeGh(`exit 0`)
		_, err := ghAuthToken(t.Context())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no token")
	})
}
