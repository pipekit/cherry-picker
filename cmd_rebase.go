package main

import (
	"fmt"

	"github.com/alan/cherry-picker/internal/commands"
	"github.com/alan/cherry-picker/internal/depmerger"
	"github.com/spf13/cobra"
)

func newRebaseCmd(configFile *string) *cobra.Command {
	return &cobra.Command{
		Use:   "rebase [pr-number]",
		Short: "Ask Renovate to rebase conflicted dependency PRs",
		Long: `Request a rebase of dependency PRs by ticking Renovate's rebase/retry
checkbox in the PR body. With no PR number, requests a rebase for every
unmerged dependency PR known to have merge conflicts; with a PR number,
requests a rebase of that dependency PR regardless of its tracked state.

Authenticates with the gh CLI login (run "gh auth login" first).`,
		Args:         cobra.MaximumNArgs(1),
		SilenceUsage: true,
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			ctx := cobraCmd.Context()
			prNumber, err := commands.ParsePRNumberFromArgs(args, false)
			if err != nil {
				return err
			}

			client, st, err := loadStateAndClient(ctx, *configFile)
			if err != nil {
				return fmt.Errorf("failed to load config: %w", err)
			}

			dv := st.DepView()
			if err := depmerger.RebasePRs(ctx, client, dv, prNumber); err != nil {
				return err
			}
			return saveDep(*configFile, dv)
		},
	}
}
