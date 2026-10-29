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

// RenovateRebaseRequested reports whether a Renovate PR body has its
// rebase/retry checkbox ticked: a rebase was asked for and Renovate hasn't
// acted on it yet (it clears the box when it does).
func RenovateRebaseRequested(body string) bool {
	return strings.Contains(body, "[x] "+renovateRebaseMarker) || strings.Contains(body, "[X] "+renovateRebaseMarker)
}

// TriggerRenovateRebase ticks the Renovate rebase/retry checkbox in a PR body;
// Renovate notices the edit and force-pushes a rebased branch. If the box is
// already ticked (an earlier request Renovate hasn't acted on, for instance
// because its run failed), it unticks and ticks it again, so Renovate sees a
// fresh edit and runs again. It is an error if the PR body has no Renovate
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
		slog.Debug("Renovate rebase checkbox already ticked: asking again", "pr", prNumber)
		unticked := untickRenovateRebaseBox(body)
		if err = c.editBody(ctx, prNumber, unticked); err != nil {
			return err
		}
	}

	slog.Debug("GitHub API: Ticking Renovate rebase checkbox", "org", c.org, "repo", c.repo, "pr", prNumber)
	return c.editBody(ctx, prNumber, newBody)
}

func (c *Client) editBody(ctx context.Context, prNumber int, body string) error {
	_, _, err := c.client.PullRequests.Edit(ctx, c.org, c.repo, prNumber, &github.PullRequest{Body: &body})
	if err != nil {
		return fmt.Errorf("failed to update body of PR #%d: %w", prNumber, err)
	}
	return nil
}

// untickRenovateRebaseBox returns body with the Renovate rebase checkbox
// unticked.
func untickRenovateRebaseBox(body string) string {
	for _, ticked := range []string{"[x] ", "[X] "} {
		body = strings.Replace(body, ticked+renovateRebaseMarker, "[ ] "+renovateRebaseMarker, 1)
	}
	return body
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
