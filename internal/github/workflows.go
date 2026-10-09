package github

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/google/go-github/v80/github"
)

// RetryFailedWorkflows retries all failed workflow runs for a PR
func (c *Client) RetryFailedWorkflows(ctx context.Context, prNumber int) error {
	// Get the PR to find its head SHA
	slog.Debug("GitHub API: Getting PR for workflow retry", "org", c.org, "repo", c.repo, "pr", prNumber)
	pr, _, err := c.client.PullRequests.Get(ctx, c.org, c.repo, prNumber)
	if err != nil {
		return fmt.Errorf("failed to get PR #%d: %w", prNumber, err)
	}

	headSHA := pr.GetHead().GetSHA()

	// Get workflow runs for the PR's head commit
	workflowRuns, err := c.getWorkflowRunsForCommit(ctx, headSHA)
	if err != nil {
		return fmt.Errorf("failed to get workflow runs for commit %s: %w", headSHA, err)
	}

	if len(workflowRuns) == 0 {
		return fmt.Errorf("no workflow runs found for PR #%d", prNumber)
	}

	// Retry failed workflow runs
	var retriedCount int
	var errors []error

	for _, run := range workflowRuns {
		// Only retry failed or cancelled runs
		if run.GetConclusion() != "failure" && run.GetConclusion() != "cancelled" && run.GetConclusion() != "timed_out" {
			continue
		}

		err := c.retryWorkflowRun(ctx, run.GetID())
		if err != nil {
			errors = append(errors, fmt.Errorf("failed to retry workflow run %d: %w", run.GetID(), err))
			continue
		}

		retriedCount++
	}

	if retriedCount == 0 {
		if len(errors) > 0 {
			return fmt.Errorf("no workflow runs were retried due to errors: %v", errors)
		}
		return fmt.Errorf("no failed workflow runs found for PR #%d", prNumber)
	}

	if len(errors) > 0 {
		return fmt.Errorf("retried %d workflow runs but %d failed: %v", retriedCount, len(errors), errors)
	}

	return nil
}

// getWorkflowRunsForCommit gets all workflow runs for a specific commit
func (c *Client) getWorkflowRunsForCommit(ctx context.Context, sha string) ([]*github.WorkflowRun, error) {
	// List workflow runs for the repository, filtered by head_sha
	opts := &github.ListWorkflowRunsOptions{
		HeadSHA: sha,
		ListOptions: github.ListOptions{
			PerPage: 100, // Get up to 100 runs
		},
	}

	slog.Debug("GitHub API: Listing workflow runs", "org", c.org, "repo", c.repo, "sha", sha)
	runs, _, err := c.client.Actions.ListRepositoryWorkflowRuns(ctx, c.org, c.repo, opts)
	if err != nil {
		return nil, err
	}

	return runs.WorkflowRuns, nil
}

// retryWorkflowRun retries a specific workflow run by re-running failed jobs
func (c *Client) retryWorkflowRun(ctx context.Context, runID int64) error {
	// Try to re-run failed jobs first (more targeted approach)
	slog.Debug("GitHub API: Rerunning failed jobs", "org", c.org, "repo", c.repo, "run_id", runID)
	_, err := c.client.Actions.RerunFailedJobsByID(ctx, c.org, c.repo, runID)
	if err != nil {
		// If re-running failed jobs doesn't work, try re-running the entire workflow
		slog.Debug("GitHub API: Rerunning entire workflow", "org", c.org, "repo", c.repo, "run_id", runID)
		_, retryErr := c.client.Actions.RerunWorkflowByID(ctx, c.org, c.repo, runID)
		if retryErr != nil {
			return fmt.Errorf("failed to retry workflow run (tried both failed jobs and full rerun): %w (original: %v)", retryErr, err)
		}
	}

	return nil
}

// MergePR merges a pull request using the specified merge method
func (c *Client) MergePR(ctx context.Context, prNumber int, mergeMethod string) error {
	// Get the PR to find its head SHA for merge validation
	slog.Debug("GitHub API: Getting PR for merge", "org", c.org, "repo", c.repo, "pr", prNumber)
	pr, _, err := c.client.PullRequests.Get(ctx, c.org, c.repo, prNumber)
	if err != nil {
		return fmt.Errorf("failed to get PR #%d: %w", prNumber, err)
	}

	// Check if PR is mergeable (can be nil, true, or false)
	if pr.Mergeable != nil && !*pr.Mergeable {
		return fmt.Errorf("PR #%d is not mergeable (conflicts may exist)", prNumber)
	}

	// Prepare merge options with squash method
	commitTitle := fmt.Sprintf("%s (#%d)", pr.GetTitle(), prNumber)
	mergeOptions := &github.PullRequestOptions{
		CommitTitle: commitTitle,
		MergeMethod: mergeMethod,
	}

	// Perform the merge
	slog.Debug("GitHub API: Merging PR", "org", c.org, "repo", c.repo, "pr", prNumber, "method", mergeMethod)
	mergeResult, _, err := c.client.PullRequests.Merge(ctx, c.org, c.repo, prNumber, "", mergeOptions)
	if err != nil {
		return fmt.Errorf("failed to merge PR #%d: %w", prNumber, err)
	}

	if !mergeResult.GetMerged() {
		return fmt.Errorf("PR #%d merge was not successful: %s", prNumber, mergeResult.GetMessage())
	}

	return nil
}

// MergePRIfGreen merges a pull request only if CI on its current head is
// green right now, asking GitHub rather than trusting recorded state: every
// check must have finished, and none failed. The merge is pinned to the
// head it checked, so a push in between fails the merge rather than
// merging untested code. DCO checks count (dependency PRs aren't filtered).
func (c *Client) MergePRIfGreen(ctx context.Context, prNumber int, mergeMethod string) error {
	pr, _, err := c.client.PullRequests.Get(ctx, c.org, c.repo, prNumber)
	if err != nil {
		return fmt.Errorf("failed to get PR #%d: %w", prNumber, err)
	}
	if pr.Mergeable != nil && !*pr.Mergeable {
		return fmt.Errorf("PR #%d is not mergeable (conflicts may exist)", prNumber)
	}
	sha := pr.GetHead().GetSHA()
	ci, err := c.GetFullCIStatusWithoutDCOFilter(ctx, sha)
	if err != nil {
		return fmt.Errorf("refusing to merge PR #%d: couldn't check its CI: %w", prNumber, err)
	}
	if ci.Status != "passing" {
		if len(ci.FailingChecks) > 0 {
			return fmt.Errorf("refusing to merge PR #%d: CI is %s (%s)", prNumber, ci.Status, strings.Join(ci.FailingChecks, ", "))
		}
		return fmt.Errorf("refusing to merge PR #%d: CI is %s", prNumber, ci.Status)
	}
	opts := &github.PullRequestOptions{
		CommitTitle: fmt.Sprintf("%s (#%d)", pr.GetTitle(), prNumber),
		MergeMethod: mergeMethod,
		SHA:         sha,
	}
	slog.Debug("GitHub API: Merging PR with green CI", "org", c.org, "repo", c.repo, "pr", prNumber, "sha", sha)
	res, _, err := c.client.PullRequests.Merge(ctx, c.org, c.repo, prNumber, "", opts)
	if err != nil {
		return fmt.Errorf("failed to merge PR #%d: %w", prNumber, err)
	}
	if !res.GetMerged() {
		return fmt.Errorf("PR #%d merge was not successful: %s", prNumber, res.GetMessage())
	}
	return nil
}

// ApprovePR approves a pull request
func (c *Client) ApprovePR(ctx context.Context, prNumber int) error {
	slog.Debug("GitHub API: Approving PR", "org", c.org, "repo", c.repo, "pr", prNumber)

	review := &github.PullRequestReviewRequest{
		Event: new("APPROVE"),
	}

	_, _, err := c.client.PullRequests.CreateReview(ctx, c.org, c.repo, prNumber, review)
	if err != nil {
		return fmt.Errorf("failed to approve PR #%d: %w", prNumber, err)
	}

	return nil
}
