package depmerger

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/alan/cherry-picker/internal/github"
)

// RebasePRs asks Renovate to rebase dependency PRs by ticking the rebase
// checkbox in the PR body. If prNumber is non-zero only that PR is rebased
// (regardless of its tracked mergeability); otherwise all unmerged PRs known
// to have merge conflicts are rebased. config is mutated in place (Mergeable
// reset to unknown); the caller persists.
func RebasePRs(ctx context.Context, client *github.Client, config *Config, prNumber int) error {
	if prNumber != 0 {
		pr, err := validateTrackedPR(config, prNumber)
		if err != nil {
			return err
		}
		if err := validatePRNotMerged(pr); err != nil {
			return err
		}
		return rebaseSinglePR(ctx, client, pr)
	}

	var rebased int
	for i := range config.TrackedPRs {
		pr := &config.TrackedPRs[i]
		if pr.Merged || !pr.HasConflicts() {
			continue
		}
		if err := rebaseSinglePR(ctx, client, pr); err != nil {
			slog.Error("Failed to request rebase for PR", "pr", pr.Number, "error", err)
			continue
		}
		rebased++
	}

	if rebased == 0 {
		fmt.Println("No dependency PRs with merge conflicts found to rebase.")
		return nil
	}

	fmt.Printf("Requested Renovate rebase for %d dependency PR(s)\n", rebased)
	return nil
}

func rebaseSinglePR(ctx context.Context, client *github.Client, pr *TrackedPR) error {
	slog.Info("Requesting Renovate rebase for PR", "pr", pr.Number)

	if err := client.TriggerRenovateRebase(ctx, pr.Number); err != nil {
		return fmt.Errorf("failed to request rebase for PR #%d: %w", pr.Number, err)
	}

	// Mergeability is unknown until Renovate rebases and the next fetch
	// re-checks it; clearing it stops status suggesting another rebase.
	pr.Mergeable = nil
	fmt.Printf("Requested Renovate rebase for PR #%d\n", pr.Number)
	return nil
}
