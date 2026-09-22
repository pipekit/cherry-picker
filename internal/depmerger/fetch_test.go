package depmerger

import (
	"context"
	"errors"
	"testing"

	"github.com/alan/cherry-picker/internal/github"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMarkClosedPRs(t *testing.T) {
	config := &Config{TrackedPRs: []TrackedPR{
		{Number: 1, Title: "still open"},
		{Number: 2, Title: "merged externally"},
		{Number: 3, Title: "closed without merging"},
		{Number: 4, Title: "already merged"},
		{Number: 5, Title: "lookup fails"},
		{Number: 6, Title: "label removed while open"},
	}}
	config.TrackedPRs[3].Merged = true

	looked := map[int]bool{}
	lookup := func(_ context.Context, number int) (*github.PR, error) {
		looked[number] = true
		switch number {
		case 2:
			return &github.PR{Number: 2, State: "closed", Merged: true}, nil
		case 3:
			return &github.PR{Number: 3, State: "closed"}, nil
		case 6:
			return &github.PR{Number: 6, State: "open"}, nil
		default:
			return nil, errors.New("boom")
		}
	}

	markClosedPRs(t.Context(), config, []github.PR{{Number: 1}}, lookup)

	byNumber := map[int]TrackedPR{}
	for _, pr := range config.TrackedPRs {
		byNumber[pr.Number] = pr
	}
	require.Len(t, config.TrackedPRs, 4)

	assert.False(t, byNumber[1].Merged, "open PR is untouched")
	assert.True(t, byNumber[2].Merged, "PR merged externally is marked merged")
	assert.NotContains(t, byNumber, 3, "PR closed without merging is dropped")
	assert.True(t, byNumber[4].Merged, "already-merged PR is kept")
	assert.False(t, byNumber[5].Merged, "PR whose state could not be fetched is left as-is")
	assert.NotContains(t, byNumber, 6, "PR that lost its label is dropped")

	assert.False(t, looked[1], "open PRs are not looked up")
	assert.False(t, looked[4], "already-merged PRs are not looked up")
}
