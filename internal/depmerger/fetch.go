package depmerger

import (
	"context"
	"fmt"

	"github.com/alan/cherry-picker/internal/github"
)

const dependenciesLabel = "type/dependencies"

// RefreshDeps fetches open PRs with the type/dependencies label and updates the
// tracked-PR list in config in place. It performs no file I/O and does not set
// LastFetchDate; the caller owns persistence and the shared timestamp.
func RefreshDeps(ctx context.Context, client *github.Client, config *Config) error {
	fmt.Printf("Fetching open PRs with label '%s' from %s/%s...\n", dependenciesLabel, config.Org, config.Repo)

	prs, err := client.GetOpenPRsWithLabel(ctx, dependenciesLabel)
	if err != nil {
		return fmt.Errorf("failed to fetch dependency PRs: %w", err)
	}

	if len(prs) == 0 {
		fmt.Println("No open dependency PRs found.")
		markClosedPRs(ctx, config, prs, client.GetPR)
		return nil
	}

	fmt.Printf("Found %d open dependency PR(s)\n", len(prs))

	newCount := 0
	updatedCount := 0

	for _, pr := range prs {
		prDetails, err := client.GetPRWithDetailsNoDCOFilter(ctx, pr.Number)
		if err != nil {
			fmt.Printf("  Warning: failed to get details for PR #%d: %v\n", pr.Number, err)
			continue
		}

		approved, err := client.IsPRApproved(ctx, pr.Number)
		if err != nil {
			fmt.Printf("  Warning: failed to check approval for PR #%d: %v\n", pr.Number, err)
		}

		if existing := FindTrackedPR(config, pr.Number); existing != nil {
			existing.Title = prDetails.Title
			existing.CIStatus = ParseCIStatus(prDetails.CIStatus)
			existing.RunAttempt = prDetails.RunAttempt
			existing.FailingChecks = prDetails.FailingChecks
			existing.Mergeable = resolveMergeable(ctx, client, prDetails)
			existing.Approved = approved
			existing.RebaseRequested = prDetails.RebaseRequested
			updatedCount++
		} else {
			config.TrackedPRs = append(config.TrackedPRs, TrackedPR{
				Number:          prDetails.Number,
				Title:           prDetails.Title,
				CIStatus:        ParseCIStatus(prDetails.CIStatus),
				RunAttempt:      prDetails.RunAttempt,
				FailingChecks:   prDetails.FailingChecks,
				Mergeable:       resolveMergeable(ctx, client, prDetails),
				Approved:        approved,
				RebaseRequested: prDetails.RebaseRequested,
				Merged:          false,
			})
			newCount++
			fmt.Printf("  Added: #%d %s\n", prDetails.Number, prDetails.Title)
		}
	}

	// Reconcile PRs that are no longer open (merged or closed externally).
	markClosedPRs(ctx, config, prs, client.GetPR)

	fmt.Printf("Dependency fetch complete: %d new, %d updated\n", newCount, updatedCount)
	return nil
}

// resolveMergeable returns the mergeability to record for a PR. Mergeability
// is only tracked for PRs that are otherwise ready to merge (CI passing); for
// any other state it is left unknown so status output and bulk rebase only
// act on PRs where conflicts are the blocker. GitHub computes mergeability
// lazily and the fetch that triggered the computation sees null, so poll for
// the answer when it is missing; nil means still unknown.
func resolveMergeable(ctx context.Context, client *github.Client, pr *github.PR) *bool {
	if ParseCIStatus(pr.CIStatus) != CIStatusPassing {
		return nil
	}
	if pr.Mergeable != nil {
		return pr.Mergeable
	}
	mergeable, err := client.GetPRMergeable(ctx, pr.Number)
	if err != nil {
		fmt.Printf("  Warning: failed to check mergeability for PR #%d: %v\n", pr.Number, err)
		return nil
	}
	return mergeable
}

// prLookup fetches a PR's current state; injected so markClosedPRs can be
// tested without a GitHub client.
type prLookup func(ctx context.Context, number int) (*github.PR, error)

// markClosedPRs reconciles tracked PRs that are no longer in the open set.
// A PR that GitHub reports merged is marked merged; one closed without
// merging (or still open but no longer labelled) is no longer wanted and is
// dropped from tracking. PRs whose state cannot be fetched are left as they
// are so a transient error never changes the file.
func markClosedPRs(ctx context.Context, config *Config, openPRs []github.PR, lookup prLookup) {
	openPRNumbers := make(map[int]bool)
	for _, pr := range openPRs {
		openPRNumbers[pr.Number] = true
	}

	kept := config.TrackedPRs[:0]
	for _, tracked := range config.TrackedPRs {
		if tracked.Merged || openPRNumbers[tracked.Number] {
			kept = append(kept, tracked)
			continue
		}

		pr, err := lookup(ctx, tracked.Number)
		if err != nil {
			fmt.Printf("  Warning: failed to check state of PR #%d: %v\n", tracked.Number, err)
			kept = append(kept, tracked)
			continue
		}
		if pr.Merged {
			tracked.Merged = true
			kept = append(kept, tracked)
			continue
		}

		reason := "closed without merging"
		if !pr.ClosedWithoutMerge() {
			reason = "label removed"
		}
		fmt.Printf("  Dropped: #%d %s (%s)\n", tracked.Number, tracked.Title, reason)
	}
	config.TrackedPRs = kept
}
