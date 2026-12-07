package github

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/google/go-github/v80/github"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestGetMergedPRsMakesNoPerPRRequests: finding the merged cherry-pick PRs
// costs the label list and the search, however many PRs the search returns.
// It once fetched every result individually, hundreds of requests on every
// daemon tick, which tripped GitHub's secondary rate limit.
func TestGetMergedPRsMakesNoPerPRRequests(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		switch r.URL.Path {
		case "/repos/o/r/labels":
			reply(w, []any{map[string]any{"name": "cherry-pick/3.7"}})
		case "/search/issues":
			var items []any
			for n := range 50 {
				items = append(items, map[string]any{
					"number":       1000 + n,
					"title":        "fix",
					"closed_at":    "2026-01-01T00:00:00Z",
					"labels":       []any{map[string]any{"name": "cherry-pick/3.7"}},
					"pull_request": map[string]any{"url": "https://api.github.com/repos/o/r/pulls/1"},
				})
			}
			reply(w, map[string]any{"total_count": len(items), "items": items})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	gh := github.NewClient(nil)
	u, err := url.Parse(srv.URL + "/")
	require.NoError(t, err)
	gh.BaseURL = u
	c := &Client{client: gh, org: "o", repo: "r"}

	prs, err := c.GetMergedPRs(t.Context(), "main", time.Time{})
	require.NoError(t, err)
	assert.Len(t, prs, 50)
	assert.Equal(t, []string{"release-3.7"}, prs[0].CherryPickFor)
	assert.Equal(t, []string{"/repos/o/r/labels", "/search/issues"}, paths)
}

func reply(w http.ResponseWriter, v any) {
	if err := json.NewEncoder(w).Encode(v); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}
