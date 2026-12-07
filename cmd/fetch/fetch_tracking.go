package fetch

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/alan/cherry-picker/cmd"
	"github.com/alan/cherry-picker/internal/github"
)

// RefreshCherry fetches merged PRs with cherry-pick labels and reconciles the
// tracked-PR state in config in place, using the supplied client. It performs
// no file I/O and does not set LastFetchDate; the caller (the fetch command,
// status --fetch, or the daemon via internal/refresh) owns persistence and the
// shared timestamp.
func RefreshCherry(ctx context.Context, client *github.Client, config *cmd.Config, since time.Time) error {
	allPRs, err := fetchPRsFromGitHub(ctx, client, config, since)
	if err != nil {
		return err
	}

	slog.Info("Fetched PRs from GitHub", "count", len(allPRs))

	prByNumber := make(map[int]github.PR)
	for _, pr := range allPRs {
		prByNumber[pr.Number] = pr
	}

	configUpdated := false
	newPRsAdded := 0

	// Add new PRs from search results
	for _, pr := range allPRs {
		if !isPRTracked(config, pr.Number) {
			slog.Info("Found new PR", "number", pr.Number, "title", pr.Title, "url", pr.URL, "cherry_pick_labels", pr.CherryPickFor)
			addNewPR(config, pr)
			newPRsAdded++
		}
	}

	// Sync all tracked PRs with GitHub labels (including those without
	// labels anymore) and drop PRs left with no branches.
	if syncAllWithLabels(config, prByNumber) {
		configUpdated = true
	}

	if newPRsAdded > 0 {
		slog.Info("Added new PRs", "count", newPRsAdded)
	}
	if len(config.TrackedPRs) > 0 {
		slog.Info("Updating tracked PRs", "count", len(config.TrackedPRs))
		if updateAllTrackedPRs(ctx, config, client) {
			configUpdated = true
		}

		// Check releases and mark cherry-picks as released
		slog.Info("Checking releases for merged cherry-picks")
		if updateReleasedStatus(ctx, config, client) {
			configUpdated = true
		}

		// Auto-detect tracker issues for branches
		slog.Info("Detecting tracker issues for branches")
		if updateTrackerIssues(ctx, config, client) {
			configUpdated = true
		}

		// The status check above may have reverted a branch to failed (its
		// cherry-pick PR was closed without merging). If that branch's label
		// is already gone, drop it now rather than on the next fetch.
		if syncAllWithLabels(config, prByNumber) {
			configUpdated = true
		}
	}

	if configUpdated || newPRsAdded > 0 {
		slog.Info("Configuration updated", "total_tracked_prs", len(config.TrackedPRs))
	} else {
		slog.Info("No changes detected")
	}

	return nil
}

// syncAllWithLabels reconciles every tracked PR's branches with the
// cherry-pick labels GitHub currently reports (a PR absent from the search
// results has no labels), then drops PRs left with no branches. Returns
// true if anything changed.
func syncAllWithLabels(config *cmd.Config, prByNumber map[int]github.PR) bool {
	updated := false

	for i := range config.TrackedPRs {
		trackedPR := &config.TrackedPRs[i]
		pr, found := prByNumber[trackedPR.Number]
		if !found {
			// Not in the search results, so no cherry-pick labels remain;
			// syncing against an empty label set removes pending/failed
			// branches.
			pr = github.PR{Number: trackedPR.Number, CherryPickFor: []string{}}
		}
		if syncBranchesWithGitHub(config, pr) {
			updated = true
		}
	}

	if prsRemoved := removeEmptyPRs(config); prsRemoved > 0 {
		slog.Info("Removed PRs with no branches", "count", prsRemoved)
		updated = true
	}

	return updated
}

// fetchPRsFromGitHub fetches PRs from GitHub API
func fetchPRsFromGitHub(ctx context.Context, client *github.Client, config *cmd.Config, since time.Time) ([]github.PR, error) {
	slog.Info("Fetching merged PRs with cherry-pick labels", "org", config.Org, "repo", config.Repo)

	prs, err := client.GetMergedPRs(ctx, config.SourceBranch, since)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch PRs: %w", err)
	}

	return prs, nil
}

// updateAllTrackedPRs updates all existing tracked PRs by checking their cherry-pick status
func updateAllTrackedPRs(ctx context.Context, config *cmd.Config, client *github.Client) bool {
	updated := false

	for i := range config.TrackedPRs {
		trackedPR := &config.TrackedPRs[i]

		// Skip PR if all branches are already finalized (merged or released)
		allFinalized := true
		for _, status := range trackedPR.Branches {
			if status.Status != cmd.BranchStatusMerged && status.Status != cmd.BranchStatusReleased {
				allFinalized = false
				break
			}
		}
		if allFinalized {
			slog.Debug("Skipping fully finalized tracked PR", "pr", trackedPR.Number)
			continue
		}

		slog.Info("Checking tracked PR", "pr", trackedPR.Number)

		cherryPickPRs, err := client.GetCherryPickPRsFromComments(ctx, trackedPR.Number)
		if err != nil {
			slog.Warn("Failed to fetch cherry-pick PRs from comments", "pr", trackedPR.Number, "error", err)
			cherryPickPRs = []github.CherryPickPR{}
		}

		// Get list of branches we're tracking for this PR
		var branches []string
		for branch := range trackedPR.Branches {
			branches = append(branches, branch)
		}

		// Search for manual cherry-pick PRs by title
		manualCherryPicks, err := client.SearchManualCherryPickPRs(ctx, trackedPR.Number, branches)
		if err != nil {
			slog.Warn("Failed to search for manual cherry-pick PRs", "pr", trackedPR.Number, "error", err)
		} else {
			// Merge manual cherry-picks with bot cherry-picks
			cherryPickPRs = append(cherryPickPRs, manualCherryPicks...)
		}

		existingByBranch := make(map[string]github.CherryPickPR)
		for _, cp := range cherryPickPRs {
			existing, exists := existingByBranch[cp.Branch]
			if !exists {
				existingByBranch[cp.Branch] = cp
			} else if existing.Failed && !cp.Failed {
				// Non-failure always wins over failure
				existingByBranch[cp.Branch] = cp
				slog.Debug("Preferring successful cherry-pick over failure",
					"branch", cp.Branch, "pr", cp.Number)
			} else if !existing.Failed && !cp.Failed && cp.Number > existing.Number {
				// Both successes: prefer higher PR number (newer)
				existingByBranch[cp.Branch] = cp
			}
			// If existing is success and new is failure, keep existing
		}

		for branch, currentStatus := range trackedPR.Branches {
			if currentStatus.Status == cmd.BranchStatusMerged || currentStatus.Status == cmd.BranchStatusReleased {
				slog.Debug("Skipping finalized tracked PR", "pr", trackedPR.Number, "branch", branch, "status", currentStatus.Status)
				continue
			}
			slog.Info("Checking tracked PR", "pr", trackedPR.Number, "branch", branch)

			if cherryPick, cpExists := existingByBranch[branch]; cpExists {
				newStatus, fetched := determineBranchStatus(ctx, cherryPick, config, client, trackedPR)
				if currentStatus.Status != newStatus.Status ||
					(newStatus.PR != nil && (currentStatus.PR == nil || currentStatus.PR.Number != newStatus.PR.Number)) {
					trackedPR.Branches[branch] = newStatus
					updated = true
					slog.Info("Updated branch status", "pr", trackedPR.Number, "branch", branch,
						"old_status", currentStatus.Status, "new_status", newStatus.Status)
				} else if fetched && currentStatus.Status == cmd.BranchStatusPicked && currentStatus.PR != nil && newStatus.PR != nil {
					// Same PR, still picked: take its CI from the details
					// just fetched rather than fetching them again.
					changed := false
					if currentStatus.PR.CIStatus != newStatus.PR.CIStatus {
						currentStatus.PR.CIStatus = newStatus.PR.CIStatus
						changed = true
					}
					if currentStatus.PR.RunAttempt != newStatus.PR.RunAttempt {
						currentStatus.PR.RunAttempt = newStatus.PR.RunAttempt
						changed = true
					}
					// Update failing checks (only relevant when CI is failing)
					if !slicesEqual(currentStatus.PR.FailingChecks, newStatus.PR.FailingChecks) {
						currentStatus.PR.FailingChecks = newStatus.PR.FailingChecks
						changed = true
					}
					if changed {
						trackedPR.Branches[branch] = currentStatus
						updated = true
						slog.Info("Cherry-pick PR CI status updated", "pr", trackedPR.Number, "branch", branch, "ci_status", currentStatus.PR.CIStatus)
					}
				}
			} else {
				slog.Info("No existing Cherry-pick for tracked PR", "pr", trackedPR.Number, "branch", branch)
			}
		}
	}

	return updated
}

// isPRTracked checks if a PR is already being tracked
func isPRTracked(config *cmd.Config, prNumber int) bool {
	for _, trackedPR := range config.TrackedPRs {
		if trackedPR.Number == prNumber {
			return true
		}
	}
	return false
}

// determineBranchStatus determines the status for a branch based on cherry-pick
// PR info. The bool reports whether the cherry-pick PR's details were read from
// GitHub, so its CI fields are live rather than placeholders.
func determineBranchStatus(ctx context.Context, cherryPick github.CherryPickPR, _ *cmd.Config, client *github.Client, trackedPR *cmd.TrackedPR) (cmd.BranchStatus, bool) {
	if cherryPick.Failed {
		return cmd.BranchStatus{Status: cmd.BranchStatusFailed}, false
	}

	prDetails, err := client.GetPRWithDetails(ctx, cherryPick.Number)
	if err != nil {
		slog.Warn("Failed to fetch PR details", "pr", cherryPick.Number, "error", err)
		return cmd.BranchStatus{
			Status: cmd.BranchStatusPicked,
			PR: &cmd.PickPR{
				Number:     cherryPick.Number,
				Title:      fmt.Sprintf("%s (cherry-pick %s)", trackedPR.Title, cherryPick.Branch),
				CIStatus:   "unknown",
				RunAttempt: 0,
			},
		}, false
	}

	return pickPRBranchStatus(prDetails), true
}

// pickPRBranchStatus maps a cherry-pick PR's GitHub state onto a branch
// status. A cherry-pick PR that was closed without merging no longer counts
// as picked: the branch reverts to failed so it needs a decision again (pick
// it again, or remove the cherry-pick label to drop the branch). The closed
// PR is kept in the PR field so status can explain the state and so the
// state merge can tell this deliberate regression from a stale snapshot.
func pickPRBranchStatus(prDetails *github.PR) cmd.BranchStatus {
	status := cmd.BranchStatusPicked
	switch {
	case prDetails.Merged:
		status = cmd.BranchStatusMerged
	case prDetails.ClosedWithoutMerge():
		status = cmd.BranchStatusFailed
	}

	return cmd.BranchStatus{
		Status: status,
		PR: &cmd.PickPR{
			Number:        prDetails.Number,
			Title:         prDetails.Title,
			CIStatus:      cmd.ParseCIStatus(prDetails.CIStatus),
			RunAttempt:    prDetails.RunAttempt,
			FailingChecks: prDetails.FailingChecks,
		},
	}
}

// slicesEqual compares two string slices for equality
func slicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// updateLastFetchDate updates the last fetch date and saves the config
func updateLastFetchDate(configFile string, config *cmd.Config, saveConfig func(string, *cmd.Config) error) error {
	now := time.Now()
	config.LastFetchDate = &now
	if err := saveConfig(configFile, config); err != nil {
		return fmt.Errorf("failed to save configuration: %w", err)
	}
	return nil
}
