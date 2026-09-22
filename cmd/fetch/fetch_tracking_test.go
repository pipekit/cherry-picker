package fetch

import (
	"testing"

	"github.com/alan/cherry-picker/cmd"
	"github.com/alan/cherry-picker/internal/github"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPickPRBranchStatus(t *testing.T) {
	tests := []struct {
		name string
		pr   github.PR
		want cmd.BranchStatusType
	}{
		{name: "open cherry-pick PR is picked", pr: github.PR{Number: 10, State: "open"}, want: cmd.BranchStatusPicked},
		{name: "merged cherry-pick PR is merged", pr: github.PR{Number: 10, State: "closed", Merged: true}, want: cmd.BranchStatusMerged},
		{name: "cherry-pick PR closed without merging reverts to failed", pr: github.PR{Number: 10, State: "closed"}, want: cmd.BranchStatusFailed},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.pr.Title = "title"
			tt.pr.CIStatus = "passing"
			got := pickPRBranchStatus(&tt.pr)
			assert.Equal(t, tt.want, got.Status)
			require.NotNil(t, got.PR, "the cherry-pick PR must be recorded for every state")
			assert.Equal(t, 10, got.PR.Number)
			assert.Equal(t, "title", got.PR.Title)
			assert.Equal(t, cmd.CIStatusPassing, got.PR.CIStatus)
		})
	}
}

func TestSyncAllWithLabelsDropsClosedBranchWithoutLabel(t *testing.T) {
	// PR 1's cherry-pick PR was closed (branch reverted to failed, PR kept as
	// evidence) and its label is gone, so it must be dropped. PR 2 is picked
	// and keeps its history even without a label. PR 3 still has its label.
	config := &cmd.Config{TrackedPRs: []cmd.TrackedPR{
		{Number: 1, Branches: map[string]cmd.BranchStatus{
			"release-4.1": {Status: cmd.BranchStatusFailed, PR: &cmd.PickPR{Number: 10}},
		}},
		{Number: 2, Branches: map[string]cmd.BranchStatus{
			"release-4.1": {Status: cmd.BranchStatusPicked, PR: &cmd.PickPR{Number: 11}},
		}},
		{Number: 3, Branches: map[string]cmd.BranchStatus{
			"release-4.1": {Status: cmd.BranchStatusFailed, PR: &cmd.PickPR{Number: 12}},
		}},
	}}
	prByNumber := map[int]github.PR{
		3: {Number: 3, CherryPickFor: []string{"release-4.1"}},
	}

	assert.True(t, syncAllWithLabels(config, prByNumber))
	require.Len(t, config.TrackedPRs, 2)
	assert.Equal(t, 2, config.TrackedPRs[0].Number)
	assert.Equal(t, 3, config.TrackedPRs[1].Number)

	assert.False(t, syncAllWithLabels(config, prByNumber), "second pass is a no-op")
}
