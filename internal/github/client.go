// Package github provides a client for interacting with the GitHub API for PR and workflow operations.
package github

import (
	"context"
	"net/http"
	"sync/atomic"

	"github.com/google/go-github/v80/github"
	"golang.org/x/oauth2"
)

// Client wraps the GitHub API client with repository context
type Client struct {
	client   *github.Client
	org      string
	repo     string
	requests *atomic.Int64 // HTTP requests sent; shared with WithRepository copies
	// notModified counts the requests GitHub answered with a 304; shared likewise.
	notModified *atomic.Int64
}

// countingTransport counts the requests that pass through it.
type countingTransport struct {
	base http.RoundTripper
	n    *atomic.Int64
}

// RoundTrip counts the request and passes it on.
func (t countingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	t.n.Add(1)
	return t.base.RoundTrip(r)
}

// Requests returns how many HTTP requests this client has sent to GitHub, so
// callers can log what a refresh cost. Zero for a client not made by NewClient.
func (c *Client) Requests() int64 {
	if c.requests == nil {
		return 0
	}
	return c.requests.Load()
}

// NotModified returns how many of those requests GitHub answered with a 304:
// nothing had changed, so they cost no primary rate limit. Zero for a client
// not made by NewClient.
func (c *Client) NotModified() int64 {
	if c.notModified == nil {
		return 0
	}
	return c.notModified.Load()
}

// paginatedList handles paginated list operations
// fetchPage should return the items for the current page and the response with pagination info
func paginatedList[T any](fetchPage func(page int) ([]T, *github.Response, error)) ([]T, error) {
	var allItems []T
	page := 0

	for {
		items, resp, err := fetchPage(page)
		if err != nil {
			return nil, err
		}

		allItems = append(allItems, items...)

		if resp.NextPage == 0 {
			break
		}
		page = resp.NextPage
	}

	return allItems, nil
}

// NewClient creates a new GitHub client with token authentication
func NewClient(ctx context.Context, token string) *Client {
	ts := oauth2.StaticTokenSource(
		&oauth2.Token{AccessToken: token},
	)
	tc := oauth2.NewClient(ctx, ts)
	n := new(atomic.Int64)
	notModified := new(atomic.Int64)
	tc.Transport = newETagTransport(countingTransport{base: tc.Transport, n: n}, etagCacheBytes, notModified)

	return &Client{
		client:      github.NewClient(tc),
		requests:    n,
		notModified: notModified,
	}
}

// WithRepository returns a new client with org/repo context set
func (c *Client) WithRepository(org, repo string) *Client {
	return &Client{
		client:      c.client,
		org:         org,
		repo:        repo,
		requests:    c.requests,
		notModified: c.notModified,
	}
}
