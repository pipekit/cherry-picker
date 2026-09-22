// Package fetch implements the fetch command for discovering and tracking PRs with cherry-pick labels.
package fetch

import (
	"context"
	"fmt"
	"time"

	"github.com/alan/cherry-picker/cmd"
	"github.com/alan/cherry-picker/internal/commands"
	"github.com/spf13/cobra"
)

// command encapsulates the fetch command with common functionality
type command struct {
	commands.BaseCommand
	SinceDate       string
	RecheckReleases bool
}

// NewFetchCmd creates and returns the fetch command
func NewFetchCmd(globalConfigFile *string, loadConfig func(string) (*cmd.Config, error), saveConfig func(string, *cmd.Config) error) *cobra.Command {
	fetchCmd := &command{}

	command := &cobra.Command{
		Use:   "fetch",
		Short: "Fetch new merged PRs from GitHub that need cherry-picking decisions",
		Long: `Fetch new merged PRs from the source branch since the last fetch date
(or a specified date) and interactively ask whether to pick or ignore each one.

Authenticates with the gh CLI login (run "gh auth login" first).`,
		SilenceUsage: true,
		RunE: func(cobraCmd *cobra.Command, _ []string) error {
			// Initialize base command
			fetchCmd.ConfigFile = globalConfigFile
			fetchCmd.LoadConfig = loadConfig
			fetchCmd.SaveConfig = saveConfig
			if err := fetchCmd.Init(cobraCmd.Context()); err != nil {
				return err
			}

			return fetchCmd.Run(cobraCmd.Context())
		},
	}

	command.Flags().StringVarP(&fetchCmd.SinceDate, "since", "s", "", "Fetch PRs since this date (YYYY-MM-DD), defaults to last fetch date")
	command.Flags().BoolVar(&fetchCmd.RecheckReleases, "recheck-releases", false, "Force recheck of all releases (clears last_checked_release)")

	return command
}

// Run executes the fetch command
func (fc *command) Run(ctx context.Context) error {
	since, err := determineSinceDate(fc.SinceDate, fc.Config.LastFetchDate)
	if err != nil {
		return err
	}

	// Clear last checked releases if recheck flag is set
	if fc.RecheckReleases {
		fmt.Println("Forcing recheck of all releases")
		fc.Config.LastCheckedRelease = nil
	}

	if err := RefreshCherry(ctx, fc.GitHubClient, fc.Config, since); err != nil {
		return err
	}

	return updateLastFetchDate(*fc.ConfigFile, fc.Config, fc.SaveConfig)
}

// ExecuteFetch runs the fetch logic with the given config and save function.
// This is exported so other commands (e.g. status --fetch) can trigger a fetch.
func ExecuteFetch(ctx context.Context, configFile string, config *cmd.Config, saveConfig func(string, *cmd.Config) error) error {
	since, err := determineSinceDate("", config.LastFetchDate)
	if err != nil {
		return err
	}

	client, _, err := commands.InitializeGitHubClient(ctx, config)
	if err != nil {
		return err
	}

	if err := RefreshCherry(ctx, client, config, since); err != nil {
		return err
	}

	return updateLastFetchDate(configFile, config, saveConfig)
}

// SinceForFetch returns the default since-date used by a non-interactive fetch
// (no --since flag): the last fetch date, or 30 days ago on first run. The
// unified orchestrator (internal/refresh) uses this before overwriting
// LastFetchDate so the cherry-pick search window is computed correctly.
func SinceForFetch(config *cmd.Config) (time.Time, error) {
	return determineSinceDate("", config.LastFetchDate)
}

// determineSinceDate determines the date to fetch PRs from
func determineSinceDate(sinceDate string, lastFetchDate *time.Time) (time.Time, error) {
	if sinceDate != "" {
		since, err := time.Parse("2006-01-02", sinceDate)
		if err != nil {
			return time.Time{}, fmt.Errorf("invalid date format, use YYYY-MM-DD: %w", err)
		}
		return since, nil
	}

	if lastFetchDate != nil {
		return *lastFetchDate, nil
	}

	return time.Now().AddDate(0, 0, -30), nil
}
