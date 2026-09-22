package github

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/google/go-github/v80/github"
)

// renovateRebaseMarker is the HTML comment Renovate embeds next to the
// rebase/retry checkbox in the PR bodies it manages.
const renovateRebaseMarker = "<!-- rebase-check -->"

// TriggerRenovateRebase ticks the Renovate rebase/retry checkbox in a PR body;
// Renovate notices the edit and force-pushes a rebased branch. It is a no-op
// if the box is already ticked, and an error if the PR body has no Renovate
// checkbox (not a Renovate PR).
func (c *Client) TriggerRenovateRebase(ctx context.Context, prNumber int) error {
	slog.Debug("GitHub API: Getting PR for Renovate rebase", "org", c.org, "repo", c.repo, "pr", prNumber)
	pr, _, err := c.client.PullRequests.Get(ctx, c.org, c.repo, prNumber)
	if err != nil {
		return fmt.Errorf("failed to get PR #%d: %w", prNumber, err)
	}

	body := pr.GetBody()
	newBody, err := checkRenovateRebaseBox(body)
	if err != nil {
		return fmt.Errorf("PR #%d: %w", prNumber, err)
	}
	if newBody == body {
		slog.Debug("Renovate rebase checkbox already ticked", "pr", prNumber)
		return nil
	}

	slog.Debug("GitHub API: Ticking Renovate rebase checkbox", "org", c.org, "repo", c.repo, "pr", prNumber)
	_, _, err = c.client.PullRequests.Edit(ctx, c.org, c.repo, prNumber, &github.PullRequest{Body: &newBody})
	if err != nil {
		return fmt.Errorf("failed to update body of PR #%d: %w", prNumber, err)
	}
	return nil
}

// checkRenovateRebaseBox returns body with the Renovate rebase checkbox
// ticked. The body comes back unchanged when the box is already ticked; an
// error is returned when no Renovate checkbox is present.
func checkRenovateRebaseBox(body string) (string, error) {
	if !strings.Contains(body, renovateRebaseMarker) {
		return "", fmt.Errorf("no Renovate rebase checkbox found in PR body")
	}
	const unticked = "[ ] " + renovateRebaseMarker
	if !strings.Contains(body, unticked) {
		// Marker present but no unticked box: a rebase is already requested.
		return body, nil
	}
	return strings.Replace(body, unticked, "[x] "+renovateRebaseMarker, 1), nil
}
