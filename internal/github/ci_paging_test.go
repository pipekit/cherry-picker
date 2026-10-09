package github

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/google/go-github/v80/github"
)

// fakeRepo serves one PR whose head has 130 check runs over two pages:
// every one on the first page passes; failing, if set, fails on the second.
type fakeRepo struct {
	failing string
	merged  string // the sha the merge was pinned to
}

func send(w http.ResponseWriter, v map[string]any) {
	if err := json.NewEncoder(w).Encode(v); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (f *fakeRepo) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/repos/o/r/pulls/7" && r.Method == http.MethodGet:
		send(w, map[string]any{"number": 7, "title": "bump", "mergeable": true, "head": map[string]any{"sha": "abc"}})
	case r.URL.Path == "/repos/o/r/commits/abc/check-runs":
		var runs []map[string]any
		first := r.URL.Query().Get("page") == "" || r.URL.Query().Get("page") == "1"
		if r.URL.Query().Get("per_page") != "100" {
			http.Error(w, "want per_page=100", http.StatusBadRequest)
			return
		}
		n := 100
		if !first {
			n = 30
		}
		for i := range n {
			name, conclusion := fmt.Sprintf("check-%d", i), "success"
			if !first && i == 29 && f.failing != "" {
				name, conclusion = f.failing, "failure"
			}
			runs = append(runs, map[string]any{"name": name, "status": "completed", "conclusion": conclusion})
		}
		if first {
			next := *r.URL
			q := next.Query()
			q.Set("page", "2")
			next.RawQuery = q.Encode()
			w.Header().Set("Link", fmt.Sprintf(`<http://%s%s>; rel="next"`, r.Host, next.RequestURI()))
		}
		send(w, map[string]any{"total_count": 130, "check_runs": runs})
	case r.URL.Path == "/repos/o/r/commits/abc/status":
		send(w, map[string]any{"state": "success", "statuses": []any{map[string]any{"context": "ci", "state": "success"}}})
	case strings.HasPrefix(r.URL.Path, "/repos/o/r/actions/runs"):
		send(w, map[string]any{"total_count": 0, "workflow_runs": []any{}})
	case r.URL.Path == "/repos/o/r/pulls/7/merge" && r.Method == http.MethodPut:
		var body struct {
			SHA string `json:"sha"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.merged = body.SHA
		send(w, map[string]any{"merged": true})
	default:
		http.NotFound(w, r)
	}
}

func fakeClient(t *testing.T, f *fakeRepo) *Client {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	gh := github.NewClient(nil)
	u, err := url.Parse(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	gh.BaseURL = u
	return &Client{client: gh, org: "o", repo: "r"}
}

// TestCIStatusReadsEveryPage: a failure past the first page of check runs
// counts. Reading only the API's default first page once let a PR with a
// failed Lint check be recorded as passing, and merged.
func TestCIStatusReadsEveryPage(t *testing.T) {
	c := fakeClient(t, &fakeRepo{failing: "Lint"})
	res, err := c.GetFullCIStatusWithoutDCOFilter(t.Context(), "abc")
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "failing" || len(res.FailingChecks) != 1 || res.FailingChecks[0] != "Lint" {
		t.Errorf("status = %+v, want failing on Lint", res)
	}
}

func TestMergePRIfGreen(t *testing.T) {
	f := &fakeRepo{failing: "Lint"}
	err := fakeClient(t, f).MergePRIfGreen(t.Context(), 7, "squash", false)
	if err == nil || !strings.Contains(err.Error(), "refusing to merge PR #7: CI is failing (Lint)") || f.merged != "" {
		t.Errorf("red CI: err = %v, merged %q", err, f.merged)
	}
	f = &fakeRepo{}
	if err = fakeClient(t, f).MergePRIfGreen(t.Context(), 7, "squash", false); err != nil || f.merged != "abc" {
		t.Errorf("green CI: err = %v, merged at %q, want pinned to abc", err, f.merged)
	}
	// A cherry-pick PR (DCO ignored) is held to the same live check.
	f = &fakeRepo{failing: "Build"}
	err = fakeClient(t, f).MergePRIfGreen(t.Context(), 7, "squash", true)
	if err == nil || !strings.Contains(err.Error(), "CI is failing (Build)") || f.merged != "" {
		t.Errorf("cherry-pick, red CI: err = %v, merged %q", err, f.merged)
	}
}
