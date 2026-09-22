package depmerger

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func renderStatusString(config *Config) string {
	var sb strings.Builder
	RenderStatus(&sb, config, "cherry-picker", "", false)
	return sb.String()
}

func TestRenderStatusSuggestsRebaseForConflictingPR(t *testing.T) {
	out := renderStatusString(&Config{Org: "acme", Repo: "widget", TrackedPRs: []TrackedPR{
		{Number: 1, Title: "bump dep", CIStatus: CIStatusPassing, Approved: true, Mergeable: new(false)},
	}})

	assert.Contains(t, out, "merge conflicts")
	assert.Contains(t, out, "cherry-picker rebase 1")
	assert.NotContains(t, out, "cherry-picker merge 1", "conflicting PR must not suggest merge")
	assert.Contains(t, out, "1 need rebase")
}

func TestRenderStatusSuggestsMergeForMergeablePR(t *testing.T) {
	out := renderStatusString(&Config{Org: "acme", Repo: "widget", TrackedPRs: []TrackedPR{
		{Number: 1, Title: "bump dep", CIStatus: CIStatusPassing, Approved: true, Mergeable: new(true)},
	}})

	assert.Contains(t, out, "cherry-picker merge 1")
	assert.NotContains(t, out, "rebase")
}

func TestRenderStatusUnknownMergeabilityStaysMergeable(t *testing.T) {
	// nil Mergeable (not checked / GitHub still computing) must not block the
	// normal approve/merge suggestions.
	out := renderStatusString(&Config{Org: "acme", Repo: "widget", TrackedPRs: []TrackedPR{
		{Number: 1, Title: "bump dep", CIStatus: CIStatusPassing},
	}})

	assert.Contains(t, out, "cherry-picker approve 1")
	assert.NotContains(t, out, "rebase")
}
