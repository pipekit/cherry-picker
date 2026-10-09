package github

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/google/go-github/v80/github"
)

// CIStatusChecker handles checking CI status for commits, optionally filtering out DCO checks
type CIStatusChecker struct {
	client      *Client
	dcoPatterns []string
	filterDCO   bool
}

// newCIStatusChecker creates a new CI status checker with DCO filtering enabled (for cherry-picker)
func (c *Client) newCIStatusChecker() *CIStatusChecker {
	return c.newCIStatusCheckerWithOptions(true)
}

// newCIStatusCheckerWithOptions creates a new CI status checker with configurable DCO filtering
func (c *Client) newCIStatusCheckerWithOptions(filterDCO bool) *CIStatusChecker {
	checker := &CIStatusChecker{
		client:    c,
		filterDCO: filterDCO,
	}
	if filterDCO {
		checker.dcoPatterns = []string{
			"dco",
			"DCO",
			"developer-certificate-of-origin",
			"signoff",
			"sign-off",
			"signed-off-by",
		}
	}
	return checker
}

// isDCOCheck determines if a check name matches DCO patterns
// Returns false if DCO filtering is disabled
func (checker *CIStatusChecker) isDCOCheck(checkName string) bool {
	if !checker.filterDCO {
		return false
	}
	lowerName := strings.ToLower(checkName)
	for _, pattern := range checker.dcoPatterns {
		if strings.Contains(lowerName, strings.ToLower(pattern)) {
			return true
		}
	}
	return false
}

// listCheckRuns returns every check run on a commit, page by page. A big
// repo has more than the API's default page of 30: reading only the first
// page missed failures on later ones.
func (checker *CIStatusChecker) listCheckRuns(ctx context.Context, sha string) ([]*github.CheckRun, error) {
	return paginatedList(func(page int) ([]*github.CheckRun, *github.Response, error) {
		opts := &github.ListCheckRunsOptions{ListOptions: github.ListOptions{PerPage: 100, Page: page}}
		res, resp, err := checker.client.client.Checks.ListCheckRunsForRef(ctx, checker.client.org, checker.client.repo, sha, opts)
		if err != nil {
			return nil, nil, err
		}
		return res.CheckRuns, resp, nil
	})
}

// listStatuses returns every commit status on a commit, page by page.
func (checker *CIStatusChecker) listStatuses(ctx context.Context, sha string) ([]*github.RepoStatus, error) {
	return paginatedList(func(page int) ([]*github.RepoStatus, *github.Response, error) {
		opts := &github.ListOptions{PerPage: 100, Page: page}
		res, resp, err := checker.client.client.Repositories.GetCombinedStatus(ctx, checker.client.org, checker.client.repo, sha, opts)
		if err != nil {
			return nil, nil, err
		}
		return res.Statuses, resp, nil
	})
}

// GetStatus returns the overall CI status for a commit SHA
func (checker *CIStatusChecker) GetStatus(ctx context.Context, sha string) (string, error) {
	// Get both combined status and check runs for more accurate status
	combinedStatus, checkRunsStatus, err := checker.getDetailedStatus(ctx, sha)
	if err != nil {
		return "unknown", fmt.Errorf("failed to fetch CI status for commit %s: %w", sha, err)
	}

	return checker.aggregateStatus(combinedStatus, checkRunsStatus), nil
}

// aggregateStatus combines combined status and check runs status with priority rules
func (*CIStatusChecker) aggregateStatus(combinedStatus, checkRunsStatus string) string {
	// Priority: pending > failing > passing
	if combinedStatus == "pending" || checkRunsStatus == "pending" {
		return "pending"
	}

	if combinedStatus == "failing" || checkRunsStatus == "failing" {
		return "failing"
	}

	if combinedStatus == "passing" && checkRunsStatus == "passing" {
		return "passing"
	}

	// Default to combined status if inconclusive
	return combinedStatus
}

// getDetailedStatus fetches both traditional status checks and modern check runs
func (checker *CIStatusChecker) getDetailedStatus(ctx context.Context, sha string) (string, string, error) {
	combinedStatus, err := checker.getCombinedStatus(ctx, sha)
	if err != nil {
		return "unknown", "unknown", err
	}

	checkRunsStatus, err := checker.getCheckRunsStatus(ctx, sha)
	if err != nil {
		return combinedStatus, "unknown", err
	}

	return combinedStatus, checkRunsStatus, nil
}

// getCombinedStatus gets traditional commit status, filtering DCO checks
func (checker *CIStatusChecker) getCombinedStatus(ctx context.Context, sha string) (string, error) {
	slog.Debug("GitHub API: Getting combined status", "org", checker.client.org, "repo", checker.client.repo, "sha", sha)
	statuses, err := checker.listStatuses(ctx, sha)
	if err != nil {
		return "unknown", err
	}

	// Filter out DCO-related statuses
	var relevantStatuses []*github.RepoStatus
	for _, s := range statuses {
		if !checker.isDCOCheck(s.GetContext()) {
			relevantStatuses = append(relevantStatuses, s)
		}
	}

	if len(relevantStatuses) == 0 {
		return "unknown", nil
	}

	return checker.evaluateStatuses(relevantStatuses), nil
}

// evaluateStatuses determines overall status from a list of status checks
func (*CIStatusChecker) evaluateStatuses(statuses []*github.RepoStatus) string {
	hasFailure := false
	hasPending := false
	hasSuccess := false

	for _, s := range statuses {
		switch s.GetState() {
		case "success":
			hasSuccess = true
		case "failure", "error":
			hasFailure = true
		case "pending":
			hasPending = true
		}
	}

	// Priority: pending > failure > success
	if hasPending {
		return "pending"
	}
	if hasFailure {
		return "failing"
	}
	if hasSuccess {
		return "passing"
	}

	return "unknown"
}

// getCheckRunsStatus gets status from GitHub Actions and modern check runs
func (checker *CIStatusChecker) getCheckRunsStatus(ctx context.Context, sha string) (string, error) {
	slog.Debug("GitHub API: Listing check runs", "org", checker.client.org, "repo", checker.client.repo, "sha", sha)
	checkRuns, err := checker.listCheckRuns(ctx, sha)
	if err != nil {
		return "unknown", err
	}

	if len(checkRuns) == 0 {
		return "unknown", nil
	}

	hasRunning := false
	hasFailed := false
	hasCompleted := false

	for _, run := range checkRuns {
		// Skip DCO checks
		if checker.isDCOCheck(run.GetName()) {
			continue
		}

		switch run.GetStatus() {
		case "queued", "in_progress":
			hasRunning = true
		case "completed":
			hasCompleted = true
			if run.GetConclusion() == "failure" || run.GetConclusion() == "cancelled" || run.GetConclusion() == "timed_out" {
				hasFailed = true
			}
		}
	}

	// Priority: running > failed > completed
	if hasRunning {
		return "pending", nil
	}
	if hasFailed {
		return "failing", nil
	}
	if hasCompleted {
		return "passing", nil
	}

	return "unknown", nil
}

// GetRunAttempt returns the maximum run_attempt from workflow runs for a given SHA
// run_attempt starts at 1 for the first run, 2 for first retry, etc.
func (checker *CIStatusChecker) GetRunAttempt(ctx context.Context, sha string) (int, error) {
	// Get workflow runs for this commit directly
	slog.Debug("GitHub API: Listing workflow runs for commit", "org", checker.client.org, "repo", checker.client.repo, "sha", sha)
	opts := &github.ListWorkflowRunsOptions{
		HeadSHA: sha,
		ListOptions: github.ListOptions{
			PerPage: 100,
		},
	}

	runs, _, err := checker.client.client.Actions.ListRepositoryWorkflowRuns(ctx, checker.client.org, checker.client.repo, opts)
	if err != nil {
		return 0, err
	}

	maxAttempt := 0
	for _, run := range runs.WorkflowRuns {
		attempt := run.GetRunAttempt()
		if attempt > maxAttempt {
			maxAttempt = attempt
		}
	}

	return maxAttempt, nil
}

// CIStatusResult holds the CI status along with details about failing checks
type CIStatusResult struct {
	Status        string
	FailingChecks []string
	RunAttempt    int
}

// GetStatusWithFailingChecks returns CI status along with names of failing checks
func (checker *CIStatusChecker) GetStatusWithFailingChecks(ctx context.Context, sha string) (*CIStatusResult, error) {
	result := &CIStatusResult{}

	// Get combined status with failing check names
	combinedStatus, combinedFailing, err := checker.getCombinedStatusWithFailing(ctx, sha)
	if err != nil {
		return &CIStatusResult{Status: "unknown"}, fmt.Errorf("failed to fetch CI status for commit %s: %w", sha, err)
	}

	// Get check runs status with failing check names
	checkRunsStatus, checkRunsFailing, err := checker.getCheckRunsStatusWithFailing(ctx, sha)
	if err != nil {
		// Fall back to combined status only - check runs are not critical
		slog.Debug("Failed to get check runs, using combined status only", "error", err)
		result.Status = combinedStatus
		result.FailingChecks = combinedFailing
		return result, nil //nolint:nilerr // Intentional fallback behavior
	}

	result.Status = checker.aggregateStatus(combinedStatus, checkRunsStatus)

	// Combine failing checks from both sources
	result.FailingChecks = append(result.FailingChecks, combinedFailing...)
	result.FailingChecks = append(result.FailingChecks, checkRunsFailing...)

	return result, nil
}

// getCombinedStatusWithFailing gets traditional commit status with failing check names
func (checker *CIStatusChecker) getCombinedStatusWithFailing(ctx context.Context, sha string) (string, []string, error) {
	slog.Debug("GitHub API: Getting combined status", "org", checker.client.org, "repo", checker.client.repo, "sha", sha)
	statuses, err := checker.listStatuses(ctx, sha)
	if err != nil {
		return "unknown", nil, err
	}

	var relevantStatuses []*github.RepoStatus
	var failingChecks []string

	for _, s := range statuses {
		if checker.isDCOCheck(s.GetContext()) {
			continue
		}
		relevantStatuses = append(relevantStatuses, s)
		if s.GetState() == "failure" || s.GetState() == "error" {
			failingChecks = append(failingChecks, s.GetContext())
		}
	}

	if len(relevantStatuses) == 0 {
		return "unknown", nil, nil
	}

	return checker.evaluateStatuses(relevantStatuses), failingChecks, nil
}

// getCheckRunsStatusWithFailing gets check runs status with failing check names
func (checker *CIStatusChecker) getCheckRunsStatusWithFailing(ctx context.Context, sha string) (string, []string, error) {
	slog.Debug("GitHub API: Listing check runs", "org", checker.client.org, "repo", checker.client.repo, "sha", sha)
	checkRuns, err := checker.listCheckRuns(ctx, sha)
	if err != nil {
		return "unknown", nil, err
	}

	if len(checkRuns) == 0 {
		return "unknown", nil, nil
	}

	hasRunning := false
	hasFailed := false
	hasCompleted := false
	var failingChecks []string

	for _, run := range checkRuns {
		if checker.isDCOCheck(run.GetName()) {
			continue
		}

		switch run.GetStatus() {
		case "queued", "in_progress":
			hasRunning = true
		case "completed":
			hasCompleted = true
			if run.GetConclusion() == "failure" || run.GetConclusion() == "cancelled" || run.GetConclusion() == "timed_out" {
				hasFailed = true
				failingChecks = append(failingChecks, run.GetName())
			}
		}
	}

	if hasRunning {
		return "pending", nil, nil
	}
	if hasFailed {
		return "failing", failingChecks, nil
	}
	if hasCompleted {
		return "passing", nil, nil
	}

	return "unknown", nil, nil
}

// GetCIStatusWithoutDCOFilter returns CI status for a SHA without filtering out DCO checks
// This is used by dep-merger where DCO failures should block merging
func (c *Client) GetCIStatusWithoutDCOFilter(ctx context.Context, sha string) (string, error) {
	checker := c.newCIStatusCheckerWithOptions(false)
	return checker.GetStatus(ctx, sha)
}

// GetCIStatusAndRunAttemptWithoutDCOFilter returns CI status and run attempt without DCO filtering
func (c *Client) GetCIStatusAndRunAttemptWithoutDCOFilter(ctx context.Context, sha string) (string, int, error) {
	checker := c.newCIStatusCheckerWithOptions(false)
	status, err := checker.GetStatus(ctx, sha)
	if err != nil {
		return "unknown", 0, err
	}
	runAttempt, err := checker.GetRunAttempt(ctx, sha)
	if err != nil {
		slog.Debug("Failed to get run attempt", "error", err)
		return status, 0, nil //nolint:nilerr // Don't fail if we can't get run attempt
	}
	return status, runAttempt, nil
}

// GetFullCIStatus returns complete CI status including failing check names (with DCO filtering for cherry-picker)
func (c *Client) GetFullCIStatus(ctx context.Context, sha string) (*CIStatusResult, error) {
	checker := c.newCIStatusChecker()
	result, err := checker.GetStatusWithFailingChecks(ctx, sha)
	if err != nil {
		return result, err
	}
	runAttempt, _ := checker.GetRunAttempt(ctx, sha)
	result.RunAttempt = runAttempt
	return result, nil
}

// GetFullCIStatusWithoutDCOFilter returns complete CI status without DCO filtering (for dep-merger)
func (c *Client) GetFullCIStatusWithoutDCOFilter(ctx context.Context, sha string) (*CIStatusResult, error) {
	checker := c.newCIStatusCheckerWithOptions(false)
	result, err := checker.GetStatusWithFailingChecks(ctx, sha)
	if err != nil {
		return result, err
	}
	runAttempt, _ := checker.GetRunAttempt(ctx, sha)
	result.RunAttempt = runAttempt
	return result, nil
}
