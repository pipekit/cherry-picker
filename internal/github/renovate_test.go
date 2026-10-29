package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/google/go-github/v80/github"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckRenovateRebaseBox(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		expected string
		wantErr  bool
	}{
		{
			name:     "unticked checkbox gets ticked",
			body:     "This PR contains updates.\n\n---\n\n - [ ] <!-- rebase-check -->If you want to rebase/retry this PR, check this box\n",
			expected: "This PR contains updates.\n\n---\n\n - [x] <!-- rebase-check -->If you want to rebase/retry this PR, check this box\n",
		},
		{
			name:     "already ticked checkbox is unchanged",
			body:     " - [x] <!-- rebase-check -->If you want to rebase/retry this PR, check this box\n",
			expected: " - [x] <!-- rebase-check -->If you want to rebase/retry this PR, check this box\n",
		},
		{
			name:    "no renovate checkbox",
			body:    "A hand-written PR body with a - [ ] task list but no marker",
			wantErr: true,
		},
		{
			name:    "empty body",
			body:    "",
			wantErr: true,
		},
		{
			name:     "only the rebase checkbox is ticked",
			body:     "- [ ] some other task\n - [ ] <!-- rebase-check -->If you want to rebase/retry this PR, check this box\n",
			expected: "- [ ] some other task\n - [x] <!-- rebase-check -->If you want to rebase/retry this PR, check this box\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := checkRenovateRebaseBox(tt.body)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestRenovateRebaseRequested(t *testing.T) {
	for body, want := range map[string]bool{
		" - [x] <!-- rebase-check -->If you want to rebase/retry this PR, check this box": true,
		" - [X] <!-- rebase-check -->If you want to rebase/retry this PR, check this box": true,
		" - [ ] <!-- rebase-check -->If you want to rebase/retry this PR, check this box": false,
		"- [x] a hand-written task, not Renovate's":                                       false,
	} {
		assert.Equal(t, want, RenovateRebaseRequested(body), body)
	}
}

// renovatePR is a fake GitHub holding one Renovate PR, recording the bodies
// it's edited to.
type renovatePR struct {
	body  string
	edits []string
}

func (p *renovatePR) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, p.body)
	case http.MethodPatch:
		var in struct {
			Body string `json:"body"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		p.body = in.Body
		p.edits = append(p.edits, in.Body)
		writeJSON(w, p.body)
	}
}

func writeJSON(w http.ResponseWriter, body string) {
	if err := json.NewEncoder(w).Encode(struct {
		Body   string `json:"body"`
		Number int    `json:"number"`
	}{body, 7}); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// TestTriggerRenovateRebaseAsksAgain: an unticked box is ticked once; a box
// already ticked (Renovate never acted) is unticked and ticked again, so
// Renovate sees a fresh edit.
func TestTriggerRenovateRebaseAsksAgain(t *testing.T) {
	const box = " - [%s] <!-- rebase-check -->If you want to rebase/retry this PR, check this box\n"
	for _, tc := range []struct {
		name, from string
		want       []string
	}{
		{"first request", " ", []string{"x"}},
		{"asking again", "x", []string{" ", "x"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pr := &renovatePR{body: fmt.Sprintf(box, tc.from)}
			srv := httptest.NewServer(pr)
			t.Cleanup(srv.Close)
			gh := github.NewClient(nil)
			u, err := url.Parse(srv.URL + "/")
			require.NoError(t, err)
			gh.BaseURL = u
			c := &Client{client: gh, org: "o", repo: "r"}

			require.NoError(t, c.TriggerRenovateRebase(context.Background(), 7))
			want := make([]string, len(tc.want))
			for i, s := range tc.want {
				want[i] = fmt.Sprintf(box, s)
			}
			assert.Equal(t, want, pr.edits)
		})
	}
}
