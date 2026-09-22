package state

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/alan/cherry-picker/cmd"
	"github.com/alan/cherry-picker/internal/depmerger"
	"github.com/alan/cherry-picker/internal/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func tmpConfigPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "cherry-picker.yaml")
}

func TestSaveLoadRoundTrip(t *testing.T) {
	path := tmpConfigPath(t)
	now := time.Now().UTC().Truncate(time.Second)
	in := &Config{
		Org:           "acme",
		Repo:          "widget",
		LastFetchDate: &now,
		CherryPicks: CherryPickSection{
			SourceBranch:       "main",
			AIAssistantCommand: "claude",
			LastCheckedRelease: map[string]string{"release-3.6": "v3.6.1"},
			TrackerIssues:      map[string]int{"release-3.6": 42},
			TrackedPRs: []cmd.TrackedPR{{
				Number: 100, Title: "fix",
				Branches: map[string]cmd.BranchStatus{
					"release-3.6": {Status: cmd.BranchStatusMerged, PR: &cmd.PickPR{Number: 200, CIStatus: types.CIStatusPassing}},
				},
			}},
		},
		Dependencies: DependencySection{
			TrackedPRs: []depmerger.TrackedPR{{Number: 300, Title: "bump", CIStatus: types.CIStatusPassing, Approved: true}},
		},
	}

	require.NoError(t, Save(path, in))
	out, err := Load(path)
	require.NoError(t, err)
	assert.Equal(t, in, out)
}

func TestUpdateReloadMerge(t *testing.T) {
	path := tmpConfigPath(t)
	require.NoError(t, Save(path, &Config{Org: "acme", Repo: "widget"}))

	err := Update(path, func(c *Config) error {
		c.Dependencies.TrackedPRs = append(c.Dependencies.TrackedPRs, depmerger.TrackedPR{Number: 1, Merged: true})
		return nil
	})
	require.NoError(t, err)

	out, err := Load(path)
	require.NoError(t, err)
	require.Len(t, out.Dependencies.TrackedPRs, 1)
	assert.True(t, out.Dependencies.TrackedPRs[0].Merged)
	assert.Equal(t, "acme", out.Org)
}

func TestMergeFetchedDoesNotRegressCherryBranch(t *testing.T) {
	// User advanced the branch to merged; a stale fetch snapshot still shows picked.
	cur := &Config{CherryPicks: CherryPickSection{TrackedPRs: []cmd.TrackedPR{{
		Number:   1,
		Branches: map[string]cmd.BranchStatus{"release-3.6": {Status: cmd.BranchStatusMerged}},
	}}}}
	fetched := &Config{CherryPicks: CherryPickSection{TrackedPRs: []cmd.TrackedPR{{
		Number:   1,
		Branches: map[string]cmd.BranchStatus{"release-3.6": {Status: cmd.BranchStatusPicked}},
	}}}}

	cur.MergeFetched(fetched)
	assert.Equal(t, cmd.BranchStatusMerged, cur.CherryPicks.TrackedPRs[0].Branches["release-3.6"].Status)
}

func TestMergeFetchedAdvancesCherryBranch(t *testing.T) {
	// Fetch sees the branch advance from picked to merged; it should apply.
	cur := &Config{CherryPicks: CherryPickSection{TrackedPRs: []cmd.TrackedPR{{
		Number:   1,
		Branches: map[string]cmd.BranchStatus{"release-3.6": {Status: cmd.BranchStatusPicked}},
	}}}}
	fetched := &Config{CherryPicks: CherryPickSection{TrackedPRs: []cmd.TrackedPR{{
		Number:   1,
		Branches: map[string]cmd.BranchStatus{"release-3.6": {Status: cmd.BranchStatusMerged}},
	}}}}

	cur.MergeFetched(fetched)
	assert.Equal(t, cmd.BranchStatusMerged, cur.CherryPicks.TrackedPRs[0].Branches["release-3.6"].Status)
}

func TestMergeFetchedRemovesBranchWhenLabelRemoved(t *testing.T) {
	// The cherry-pick/3.6 label was removed upstream, so the fetch snapshot no
	// longer carries the pending branch; it must not be resurrected from disk.
	cur := &Config{CherryPicks: CherryPickSection{TrackedPRs: []cmd.TrackedPR{{
		Number: 1,
		Branches: map[string]cmd.BranchStatus{
			"release-3.6": {Status: cmd.BranchStatusPending},
			"release-3.5": {Status: cmd.BranchStatusMerged},
		},
	}}}}
	fetched := &Config{CherryPicks: CherryPickSection{TrackedPRs: []cmd.TrackedPR{{
		Number:   1,
		Branches: map[string]cmd.BranchStatus{"release-3.5": {Status: cmd.BranchStatusMerged}},
	}}}}

	cur.MergeFetched(fetched)
	require.Len(t, cur.CherryPicks.TrackedPRs, 1)
	branches := cur.CherryPicks.TrackedPRs[0].Branches
	assert.NotContains(t, branches, "release-3.6", "pending branch with removed label must be deleted")
	assert.Contains(t, branches, "release-3.5", "merged branch must be kept")
}

func TestMergeFetchedRemovesFailedBranchWhenLabelRemoved(t *testing.T) {
	cur := &Config{CherryPicks: CherryPickSection{TrackedPRs: []cmd.TrackedPR{{
		Number: 1,
		Branches: map[string]cmd.BranchStatus{
			"release-3.6": {Status: cmd.BranchStatusFailed},
			"release-3.5": {Status: cmd.BranchStatusPicked},
		},
	}}}}
	fetched := &Config{CherryPicks: CherryPickSection{TrackedPRs: []cmd.TrackedPR{{
		Number:   1,
		Branches: map[string]cmd.BranchStatus{"release-3.5": {Status: cmd.BranchStatusPicked}},
	}}}}

	cur.MergeFetched(fetched)
	branches := cur.CherryPicks.TrackedPRs[0].Branches
	assert.NotContains(t, branches, "release-3.6", "failed branch with removed label must be deleted")
	assert.Contains(t, branches, "release-3.5")
}

func TestMergeFetchedDropsPRAbsentFromSnapshot(t *testing.T) {
	// All labels were removed from PR 1, so the fetch removed it entirely; PR 2
	// is still tracked and must survive.
	cur := &Config{CherryPicks: CherryPickSection{TrackedPRs: []cmd.TrackedPR{
		{Number: 1, Branches: map[string]cmd.BranchStatus{"release-3.6": {Status: cmd.BranchStatusPending}}},
		{Number: 2, Branches: map[string]cmd.BranchStatus{"release-3.6": {Status: cmd.BranchStatusPending}}},
	}}}
	fetched := &Config{CherryPicks: CherryPickSection{TrackedPRs: []cmd.TrackedPR{
		{Number: 2, Branches: map[string]cmd.BranchStatus{"release-3.6": {Status: cmd.BranchStatusPending}}},
	}}}

	cur.MergeFetched(fetched)
	require.Len(t, cur.CherryPicks.TrackedPRs, 1)
	assert.Equal(t, 2, cur.CherryPicks.TrackedPRs[0].Number)
}

func TestMergeFetchedKeepsAdvancedBranchesOfAbsentPR(t *testing.T) {
	// A PR absent from the snapshot keeps its picked/merged history; only its
	// pending/failed branches are deleted.
	cur := &Config{CherryPicks: CherryPickSection{TrackedPRs: []cmd.TrackedPR{{
		Number: 1,
		Branches: map[string]cmd.BranchStatus{
			"release-3.6": {Status: cmd.BranchStatusPending},
			"release-3.5": {Status: cmd.BranchStatusMerged},
		},
	}}}}
	fetched := &Config{CherryPicks: CherryPickSection{}}

	cur.MergeFetched(fetched)
	require.Len(t, cur.CherryPicks.TrackedPRs, 1)
	branches := cur.CherryPicks.TrackedPRs[0].Branches
	assert.NotContains(t, branches, "release-3.6")
	assert.Contains(t, branches, "release-3.5")
}

func TestMergeCherryViewStaysAdditive(t *testing.T) {
	// A command view saved after a long session must not delete a PR or branch
	// a concurrent daemon tick wrote in the meantime.
	cur := &Config{CherryPicks: CherryPickSection{TrackedPRs: []cmd.TrackedPR{
		{Number: 1, Branches: map[string]cmd.BranchStatus{
			"release-3.6": {Status: cmd.BranchStatusPending},
			"release-3.5": {Status: cmd.BranchStatusPending},
		}},
		{Number: 2, Branches: map[string]cmd.BranchStatus{"release-3.6": {Status: cmd.BranchStatusPending}}},
	}}}
	view := cur.CherryView()
	view.TrackedPRs = []cmd.TrackedPR{
		{Number: 1, Branches: map[string]cmd.BranchStatus{"release-3.6": {Status: cmd.BranchStatusPicked}}},
	}

	cur.MergeCherryView(view)
	require.Len(t, cur.CherryPicks.TrackedPRs, 2, "PR 2 written concurrently must survive a view save")
	branches := cur.CherryPicks.TrackedPRs[0].Branches
	assert.Contains(t, branches, "release-3.5", "branch absent from the view must survive")
	assert.Equal(t, cmd.BranchStatusPicked, branches["release-3.6"].Status)
}

func TestMergeDepMonotonicFlagsAndFreshCI(t *testing.T) {
	// User approved+merged PR 1; stale fetch shows neither, but fresher CI.
	cur := &Config{Dependencies: DependencySection{TrackedPRs: []depmerger.TrackedPR{
		{Number: 1, Approved: true, Merged: true, CIStatus: types.CIStatusPending},
	}}}
	fetched := &Config{Dependencies: DependencySection{TrackedPRs: []depmerger.TrackedPR{
		{Number: 1, Approved: false, Merged: false, CIStatus: types.CIStatusPassing},
		{Number: 2, CIStatus: types.CIStatusFailing},
	}}}

	cur.MergeFetched(fetched)
	require.Len(t, cur.Dependencies.TrackedPRs, 2)
	assert.True(t, cur.Dependencies.TrackedPRs[0].Approved, "approval must not be reverted")
	assert.True(t, cur.Dependencies.TrackedPRs[0].Merged, "merged must not be reverted")
	assert.Equal(t, types.CIStatusPassing, cur.Dependencies.TrackedPRs[0].CIStatus, "CI should refresh")
	assert.Equal(t, 2, cur.Dependencies.TrackedPRs[1].Number, "new PR added")
}

func TestMergeDepTakesIncomingMergeability(t *testing.T) {
	// Mergeability tracks GitHub truth like the CI fields: a fetch that saw the
	// PR become conflicted (or a rebase that reset it to unknown) must win.
	cur := &Config{Dependencies: DependencySection{TrackedPRs: []depmerger.TrackedPR{
		{Number: 1, CIStatus: types.CIStatusPassing, Mergeable: new(true)},
		{Number: 2, CIStatus: types.CIStatusPassing, Mergeable: new(false)},
	}}}
	fetched := &Config{Dependencies: DependencySection{TrackedPRs: []depmerger.TrackedPR{
		{Number: 1, CIStatus: types.CIStatusPassing, Mergeable: new(false)},
		{Number: 2, CIStatus: types.CIStatusPassing},
	}}}

	cur.MergeFetched(fetched)
	require.NotNil(t, cur.Dependencies.TrackedPRs[0].Mergeable)
	assert.False(t, *cur.Dependencies.TrackedPRs[0].Mergeable, "newly conflicted PR must be recorded")
	assert.Nil(t, cur.Dependencies.TrackedPRs[1].Mergeable, "reset-to-unknown must be applied")
}

func TestViewsRoundTrip(t *testing.T) {
	c := &Config{Org: "acme", Repo: "widget", CherryPicks: CherryPickSection{SourceBranch: "main"}}
	cv := c.CherryView()
	assert.Equal(t, "acme", cv.Org)
	assert.Equal(t, "main", cv.SourceBranch)
	dv := c.DepView()
	assert.Equal(t, "widget", dv.Repo)
}

func TestMergeFetchedRegressesPickedBranchWhenPickPRClosed(t *testing.T) {
	// The fetch saw cherry-pick PR 10 closed without merging and reports the
	// branch as failed, naming that PR. This is the one allowed regression.
	cur := &Config{CherryPicks: CherryPickSection{TrackedPRs: []cmd.TrackedPR{{
		Number:   1,
		Branches: map[string]cmd.BranchStatus{"release-3.6": {Status: cmd.BranchStatusPicked, PR: &cmd.PickPR{Number: 10}}},
	}}}}
	fetched := &Config{CherryPicks: CherryPickSection{TrackedPRs: []cmd.TrackedPR{{
		Number:   1,
		Branches: map[string]cmd.BranchStatus{"release-3.6": {Status: cmd.BranchStatusFailed, PR: &cmd.PickPR{Number: 10}}},
	}}}}

	cur.MergeFetched(fetched)
	branch := cur.CherryPicks.TrackedPRs[0].Branches["release-3.6"]
	assert.Equal(t, cmd.BranchStatusFailed, branch.Status)
	require.NotNil(t, branch.PR)
	assert.Equal(t, 10, branch.PR.Number, "closed PR is retained as evidence")
}

func TestMergeFetchedKeepsPickedBranchWhenDifferentPRClosed(t *testing.T) {
	// A stale tick saw the old cherry-pick PR 10 closed, but the user picked
	// again mid-tick and created PR 11; the new pick must survive.
	cur := &Config{CherryPicks: CherryPickSection{TrackedPRs: []cmd.TrackedPR{{
		Number:   1,
		Branches: map[string]cmd.BranchStatus{"release-3.6": {Status: cmd.BranchStatusPicked, PR: &cmd.PickPR{Number: 11}}},
	}}}}
	fetched := &Config{CherryPicks: CherryPickSection{TrackedPRs: []cmd.TrackedPR{{
		Number:   1,
		Branches: map[string]cmd.BranchStatus{"release-3.6": {Status: cmd.BranchStatusFailed, PR: &cmd.PickPR{Number: 10}}},
	}}}}

	cur.MergeFetched(fetched)
	branch := cur.CherryPicks.TrackedPRs[0].Branches["release-3.6"]
	assert.Equal(t, cmd.BranchStatusPicked, branch.Status)
	assert.Equal(t, 11, branch.PR.Number)
}

func TestMergeFetchedDropsClosedBranchWhenLabelRemoved(t *testing.T) {
	// After the closed cherry-pick PR reverted the branch to failed, the label
	// was removed upstream, so the snapshot no longer carries the branch or
	// the PR; both must be dropped rather than retained as history.
	cur := &Config{CherryPicks: CherryPickSection{TrackedPRs: []cmd.TrackedPR{{
		Number:   1,
		Branches: map[string]cmd.BranchStatus{"release-3.6": {Status: cmd.BranchStatusFailed, PR: &cmd.PickPR{Number: 10}}},
	}}}}
	fetched := &Config{CherryPicks: CherryPickSection{}}

	cur.MergeFetched(fetched)
	assert.Empty(t, cur.CherryPicks.TrackedPRs)
}

func TestMergeFetchedDropsDepPRAbsentFromSnapshot(t *testing.T) {
	// The fetch dropped PR 1 (closed without merging). PR 3 was merged on disk
	// mid-tick and is absent from the snapshot too, but a merge is a terminal
	// user action and must survive.
	cur := &Config{Dependencies: DependencySection{TrackedPRs: []depmerger.TrackedPR{
		{Number: 1, CIStatus: types.CIStatusFailing},
		{Number: 2, CIStatus: types.CIStatusPassing},
		{Number: 3, CIStatus: types.CIStatusPassing, Merged: true},
	}}}
	fetched := &Config{Dependencies: DependencySection{TrackedPRs: []depmerger.TrackedPR{
		{Number: 2, CIStatus: types.CIStatusPassing},
	}}}

	cur.MergeFetched(fetched)
	require.Len(t, cur.Dependencies.TrackedPRs, 2)
	assert.Equal(t, 2, cur.Dependencies.TrackedPRs[0].Number)
	assert.Equal(t, 3, cur.Dependencies.TrackedPRs[1].Number)
	assert.True(t, cur.Dependencies.TrackedPRs[1].Merged)
}

func TestMergeDepViewStaysAdditive(t *testing.T) {
	// A command view (e.g. from approve) must not delete a PR a concurrent
	// daemon tick added in the meantime.
	cur := &Config{Dependencies: DependencySection{TrackedPRs: []depmerger.TrackedPR{
		{Number: 1, CIStatus: types.CIStatusPassing},
		{Number: 2, CIStatus: types.CIStatusPassing},
	}}}
	view := cur.DepView()
	view.TrackedPRs = []depmerger.TrackedPR{{Number: 1, CIStatus: types.CIStatusPassing, Approved: true}}

	cur.MergeDepView(view)
	require.Len(t, cur.Dependencies.TrackedPRs, 2, "PR 2 written concurrently must survive a view save")
	assert.True(t, cur.Dependencies.TrackedPRs[0].Approved)
}
