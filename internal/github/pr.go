package github

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/go-github/v80/github"
)

// GetMergedPRs fetches all merged PRs to the specified branch with cherry-pick labels
// Note: The _since parameter is kept for potential future use but is not currently used in queries
func (c *Client) GetMergedPRs(ctx context.Context, branch string, _since time.Time) ([]PR, error) {
	labels, err := c.ListLabels(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list labels: %w", err)
	}

	cherryPickLabels := filterCherryPickLabels(labels)
	if len(cherryPickLabels) == 0 {
		return []PR{}, nil
	}

	query := buildSearchQuery(c.org, c.repo, branch, cherryPickLabels)
	return c.searchPRs(ctx, query)
}

// filterCherryPickLabels filters labels to only those starting with "cherry-pick"
func filterCherryPickLabels(labels []*github.Label) []string {
	var cherryPickLabels []string
	for _, label := range labels {
		if strings.HasPrefix(label.GetName(), "cherry-pick") {
			cherryPickLabels = append(cherryPickLabels, label.GetName())
		}
	}
	return cherryPickLabels
}

// buildSearchQuery constructs a GitHub search query for merged PRs with cherry-pick labels
func buildSearchQuery(org, repo, branch string, labels []string) string {
	var parts []string
	parts = append(parts, fmt.Sprintf("repo:%s/%s", org, repo))
	parts = append(parts, "is:pr")
	parts = append(parts, "is:merged")
	parts = append(parts, fmt.Sprintf("base:%s", branch))

	// GitHub supports OR for labels using comma-separated values
	if len(labels) > 0 {
		parts = append(parts, fmt.Sprintf("label:%s", strings.Join(labels, ",")))
	}

	return strings.Join(parts, " ")
}

// searchPRs executes a search query and returns matching PRs
func (c *Client) searchPRs(ctx context.Context, query string) ([]PR, error) {
	opts := &github.SearchOptions{
		Sort:  "updated",
		Order: "desc",
		ListOptions: github.ListOptions{
			PerPage: 100,
		},
	}

	var allPRs []PR

	for {
		slog.Debug("GitHub API: Searching issues/PRs", "query", query, "page", opts.Page)
		result, resp, err := c.client.Search.Issues(ctx, query, opts)
		if err != nil {
			return nil, fmt.Errorf("failed to search PRs: %w", err)
		}

		slog.Debug("GitHub search results", "total_count", result.GetTotal(), "returned_count", len(result.Issues), "page", opts.Page)

		for _, issue := range result.Issues {
			if !issue.IsPullRequest() {
				slog.Debug("Skipping non-PR issue", "number", issue.GetNumber())
				continue
			}

			cherryPickBranches := extractCherryPickBranchesFromLabels(issue.Labels)
			if len(cherryPickBranches) == 0 {
				slog.Debug("Skipping PR with no cherry-pick labels", "pr", issue.GetNumber(), "label_count", len(issue.Labels))
				continue
			}

			var sha string
			if issue.PullRequestLinks != nil && issue.PullRequestLinks.URL != nil {
				prNum := issue.GetNumber()
				slog.Debug("GitHub API: Getting PR details", "org", extractOrgFromIssue(issue), "repo", extractRepoFromIssue(issue), "pr", prNum)
				pr, _, err := c.client.PullRequests.Get(ctx, extractOrgFromIssue(issue), extractRepoFromIssue(issue), prNum)
				if err == nil && pr.MergeCommitSHA != nil {
					sha = pr.GetMergeCommitSHA()
				}
			}

			allPRs = append(allPRs, PR{
				Number:        issue.GetNumber(),
				Title:         issue.GetTitle(),
				URL:           issue.GetHTMLURL(),
				SHA:           sha,
				Merged:        issue.ClosedAt != nil,
				CIStatus:      "unknown",
				CherryPickFor: cherryPickBranches,
			})
		}

		if resp.NextPage == 0 {
			break
		}
		opts.Page = resp.NextPage
	}

	return allPRs, nil
}

// extractCherryPickBranchesFromLabels extracts target branches from cherry-pick/* labels
// For example, "cherry-pick/3.6" becomes "release-3.6"
func extractCherryPickBranchesFromLabels(labels []*github.Label) []string {
	var branches []string
	for _, label := range labels {
		labelName := label.GetName()
		if after, ok := strings.CutPrefix(labelName, "cherry-pick/"); ok {
			version := after
			branch := "release-" + version
			branches = append(branches, branch)
		}
	}
	return branches
}

// extractOrgFromIssue extracts org from issue repository URL
func extractOrgFromIssue(issue *github.Issue) string {
	if issue.Repository == nil {
		return ""
	}
	if issue.Repository.Owner == nil {
		return ""
	}
	return issue.Repository.Owner.GetLogin()
}

// extractRepoFromIssue extracts repo name from issue
func extractRepoFromIssue(issue *github.Issue) string {
	if issue.Repository == nil {
		return ""
	}
	return issue.Repository.GetName()
}

// GetOpenPRs fetches open PRs targeting the specified branch
func (c *Client) GetOpenPRs(ctx context.Context, branch string) ([]PR, error) {
	prs, err := paginatedList(func(page int) ([]*github.PullRequest, *github.Response, error) {
		opts := &github.PullRequestListOptions{
			State:     "open",
			Base:      branch,
			Sort:      "updated",
			Direction: "desc",
			ListOptions: github.ListOptions{
				PerPage: 100,
				Page:    page,
			},
		}
		slog.Debug("GitHub API: Listing pull requests", "org", c.org, "repo", c.repo, "base", branch, "state", "open", "page", page)
		return c.client.PullRequests.List(ctx, c.org, c.repo, opts)
	})
	if err != nil {
		return nil, fmt.Errorf("failed to fetch open pull requests: %w", err)
	}

	// Convert to our PR type
	var allPRs []PR
	for _, pr := range prs {
		allPRs = append(allPRs, PR{
			Number:   pr.GetNumber(),
			Title:    pr.GetTitle(),
			URL:      pr.GetHTMLURL(),
			SHA:      pr.GetHead().GetSHA(), // Use head SHA for open PRs
			Merged:   false,                 // Open PRs are not merged
			CIStatus: "unknown",             // CI status not fetched for listing
		})
	}

	return allPRs, nil
}

// GetPR fetches details for a specific PR by number
func (c *Client) GetPR(ctx context.Context, number int) (*PR, error) {
	slog.Debug("GitHub API: Getting PR", "org", c.org, "repo", c.repo, "pr", number)
	pr, _, err := c.client.PullRequests.Get(ctx, c.org, c.repo, number)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch PR #%d: %w", number, err)
	}

	return &PR{
		Number:   pr.GetNumber(),
		Title:    pr.GetTitle(),
		URL:      pr.GetHTMLURL(),
		SHA:      pr.GetMergeCommitSHA(),
		State:    pr.GetState(),
		Merged:   pr.MergedAt != nil,
		CIStatus: "unknown", // CI status not fetched in simple PR fetch
	}, nil
}

// GetPRWithDetails fetches detailed information for a specific PR including CI status, retry count, and failing checks
func (c *Client) GetPRWithDetails(ctx context.Context, number int) (*PR, error) {
	slog.Debug("GitHub API: Getting PR with details", "org", c.org, "repo", c.repo, "pr", number)
	pr, _, err := c.client.PullRequests.Get(ctx, c.org, c.repo, number)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch PR #%d: %w", number, err)
	}

	sha := pr.GetHead().GetSHA()

	// Get full CI status including failing check names
	ciResult, err := c.GetFullCIStatus(ctx, sha)
	if err != nil {
		// Don't fail the whole request if we can't get CI status
		ciResult = &CIStatusResult{Status: "unknown"}
	}

	return &PR{
		Number:        pr.GetNumber(),
		Title:         pr.GetTitle(),
		URL:           pr.GetHTMLURL(),
		SHA:           pr.GetMergeCommitSHA(),
		State:         pr.GetState(),
		Merged:        pr.MergedAt != nil,
		CIStatus:      ciResult.Status,
		RunAttempt:    ciResult.RunAttempt,
		FailingChecks: ciResult.FailingChecks,
	}, nil
}

// GetPRHeadBranch returns the head branch name for a PR (used for force pushing)
func (c *Client) GetPRHeadBranch(ctx context.Context, number int) (string, error) {
	slog.Debug("GitHub API: Getting PR head branch", "org", c.org, "repo", c.repo, "pr", number)
	pr, _, err := c.client.PullRequests.Get(ctx, c.org, c.repo, number)
	if err != nil {
		return "", fmt.Errorf("failed to fetch PR #%d: %w", number, err)
	}
	return pr.GetHead().GetRef(), nil
}

// GetOpenPRsWithLabel fetches open PRs with a specific label
func (c *Client) GetOpenPRsWithLabel(ctx context.Context, label string) ([]PR, error) {
	query := fmt.Sprintf("repo:%s/%s is:pr is:open label:%s", c.org, c.repo, label)

	opts := &github.SearchOptions{
		Sort:  "updated",
		Order: "desc",
		ListOptions: github.ListOptions{
			PerPage: 100,
		},
	}

	var allPRs []PR

	for {
		slog.Debug("GitHub API: Searching open PRs with label", "query", query, "page", opts.Page)
		result, resp, err := c.client.Search.Issues(ctx, query, opts)
		if err != nil {
			return nil, fmt.Errorf("failed to search PRs with label %s: %w", label, err)
		}

		for _, issue := range result.Issues {
			if !issue.IsPullRequest() {
				continue
			}

			allPRs = append(allPRs, PR{
				Number:   issue.GetNumber(),
				Title:    issue.GetTitle(),
				URL:      issue.GetHTMLURL(),
				Merged:   false,
				CIStatus: "unknown",
			})
		}

		if resp.NextPage == 0 {
			break
		}
		opts.Page = resp.NextPage
	}

	return allPRs, nil
}

// GetPRWithDetailsNoDCOFilter fetches PR details with CI status that respects DCO checks
func (c *Client) GetPRWithDetailsNoDCOFilter(ctx context.Context, number int) (*PR, error) {
	slog.Debug("GitHub API: Getting PR with details (no DCO filter)", "org", c.org, "repo", c.repo, "pr", number)
	pr, _, err := c.client.PullRequests.Get(ctx, c.org, c.repo, number)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch PR #%d: %w", number, err)
	}

	sha := pr.GetHead().GetSHA()

	// Get full CI status without DCO filtering, including failing check names
	ciResult, err := c.GetFullCIStatusWithoutDCOFilter(ctx, sha)
	if err != nil {
		ciResult = &CIStatusResult{Status: "unknown"}
	}

	return &PR{
		Number:          pr.GetNumber(),
		Title:           pr.GetTitle(),
		URL:             pr.GetHTMLURL(),
		SHA:             sha,
		State:           pr.GetState(),
		Merged:          pr.MergedAt != nil,
		Mergeable:       pr.Mergeable,
		CIStatus:        ciResult.Status,
		RunAttempt:      ciResult.RunAttempt,
		FailingChecks:   ciResult.FailingChecks,
		RebaseRequested: RenovateRebaseRequested(pr.GetBody()),
	}, nil
}

// GitHub computes mergeability lazily: a GET after the base branch has moved
// returns null and triggers a background recompute, so a single fetch often
// sees no answer. Poll a few times before giving up.
const (
	mergeableRetries    = 3
	mergeableRetryDelay = 2 * time.Second
)

// GetPRMergeable returns whether GitHub can cleanly merge the PR, polling
// briefly while GitHub computes it. Returns nil if it is still unknown after
// the retries.
func (c *Client) GetPRMergeable(ctx context.Context, number int) (*bool, error) {
	for attempt := 0; ; attempt++ {
		slog.Debug("GitHub API: Getting PR mergeability", "org", c.org, "repo", c.repo, "pr", number, "attempt", attempt)
		pr, _, err := c.client.PullRequests.Get(ctx, c.org, c.repo, number)
		if err != nil {
			return nil, fmt.Errorf("failed to fetch PR #%d: %w", number, err)
		}
		if pr.Mergeable != nil || attempt == mergeableRetries {
			return pr.Mergeable, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(mergeableRetryDelay):
		}
	}
}

// IsPRApproved checks if a PR has at least one approval review
func (c *Client) IsPRApproved(ctx context.Context, number int) (bool, error) {
	slog.Debug("GitHub API: Checking PR approval status", "org", c.org, "repo", c.repo, "pr", number)

	reviews, _, err := c.client.PullRequests.ListReviews(ctx, c.org, c.repo, number, &github.ListOptions{
		PerPage: 100,
	})
	if err != nil {
		return false, fmt.Errorf("failed to list reviews for PR #%d: %w", number, err)
	}

	for _, review := range reviews {
		if review.GetState() == "APPROVED" {
			return true, nil
		}
	}

	return false, nil
}

// CreatePR creates a new pull request
func (c *Client) CreatePR(ctx context.Context, title, body, head, base string) (int, error) {
	newPR := &github.NewPullRequest{
		Title: &title,
		Body:  &body,
		Head:  &head,
		Base:  &base,
	}

	slog.Debug("GitHub API: Creating PR", "org", c.org, "repo", c.repo, "head", head, "base", base)
	pr, _, err := c.client.PullRequests.Create(ctx, c.org, c.repo, newPR)
	if err != nil {
		return 0, err
	}

	return pr.GetNumber(), nil
}
