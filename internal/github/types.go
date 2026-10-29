package github

import "time"

// PR represents a pull request from GitHub
type PR struct {
	Number        int
	Title         string
	URL           string
	SHA           string
	State         string // "open" or "closed" as reported by GitHub; merged PRs are also closed
	Merged        bool
	Mergeable     *bool    // Whether GitHub can cleanly merge the PR; nil while GitHub is still computing it
	CIStatus      string   // "passing", "failing", "pending", or "unknown"
	RunAttempt    int      // Maximum run_attempt from workflow runs (1 = first run, 2 = one retry, etc.)
	FailingChecks []string // Names of failing CI checks (only populated when CIStatus is "failing")
	CherryPickFor []string // Target branches extracted from cherry-pick/* labels
	// RebaseRequested means the PR is Renovate's and its rebase/retry box is
	// ticked: a rebase was asked for and Renovate hasn't acted on it yet.
	RebaseRequested bool
}

// ClosedWithoutMerge reports whether the PR was closed without being merged.
// Search results do not carry State, so this is only meaningful for PRs
// fetched individually (GetPR, GetPRWithDetails, ...).
func (p *PR) ClosedWithoutMerge() bool {
	return p.State == "closed" && !p.Merged
}

// Commit represents a commit from GitHub
type Commit struct {
	SHA     string
	Message string
	Author  string
	Date    time.Time
}

// CherryPickPR represents a cherry-pick PR created by a bot
type CherryPickPR struct {
	Number     int
	Branch     string
	OriginalPR int
	Failed     bool // True if cherry-pick attempt failed
}

// Release represents a GitHub release
type Release struct {
	TagName     string
	Name        string
	CreatedAt   time.Time
	PublishedAt time.Time
}

// Issue represents a GitHub issue
type Issue struct {
	Number int
	Title  string
	Body   string
	URL    string
	State  string
}

// Comment represents a GitHub issue comment
type Comment struct {
	ID        int64
	Body      string
	User      string
	CreatedAt time.Time
	UpdatedAt time.Time
}
