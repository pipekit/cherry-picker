package deck_test

import (
	"slices"
	"testing"

	"github.com/alan/cherry-picker/cmd"
	"github.com/alan/cherry-picker/internal/deck"
	"github.com/alan/cherry-picker/internal/depmerger"
	"github.com/alan/cherry-picker/internal/state"
)

func testState() *state.Config {
	st := &state.Config{Org: "argoproj", Repo: "argo-workflows"}
	st.Dependencies.TrackedPRs = []depmerger.TrackedPR{
		{Number: 5, Title: "bump a", CIStatus: depmerger.CIStatusFailing, RunAttempt: 2, FailingChecks: []string{"e2e", "Lint"}},
		{Number: 4, Title: "bump b", CIStatus: depmerger.CIStatusPassing, Mergeable: new(true)},
		{Number: 3, Title: "bump c", CIStatus: depmerger.CIStatusPassing, Mergeable: new(false)},
		{Number: 8, Title: "bump h", CIStatus: depmerger.CIStatusPassing, Mergeable: new(false), RebaseRequested: true},
		{Number: 2, Title: "bump d", CIStatus: depmerger.CIStatusPassing, Approved: true},
		{Number: 1, Title: "bump e", CIStatus: depmerger.CIStatusPending},
		{Number: 6, Title: "bump f", Merged: true},
		{Number: 7, Title: "bump g", CIStatus: depmerger.CIStatusFailing, RunAttempt: 3},
	}
	st.CherryPicks.TrackedPRs = []cmd.TrackedPR{
		{Number: 100, Title: "fix x", Branches: map[string]cmd.BranchStatus{
			"release-3.7": {Status: cmd.BranchStatusFailed},
			"release-3.6": {Status: cmd.BranchStatusPicked, PR: &cmd.PickPR{Number: 201, CIStatus: cmd.CIStatusPassing}},
			"release-3.5": {Status: cmd.BranchStatusPending},
		}},
		{Number: 101, Title: "fix y", Branches: map[string]cmd.BranchStatus{
			"release-3.7": {Status: cmd.BranchStatusPicked, PR: &cmd.PickPR{Number: 202, CIStatus: cmd.CIStatusFailing}},
			"release-3.6": {Status: cmd.BranchStatusMerged},
		}},
	}
	return st
}

func ids(cards []deck.Card) []string {
	out := make([]string, len(cards))
	for i, c := range cards {
		out[i] = c.ID
	}
	return out
}

func TestDeps(t *testing.T) {
	o := deck.Build(testState(), "/bin/cherry-picker", "/home/me/cp.yaml")
	pre := "github-com-argoproj-argo-workflows-pull-"
	want := []string{pre + "2", pre + "4", pre + "3", pre + "8", pre + "5", pre + "7"} // merge, approve+merge, rebase, rebase asked, retry, needs a look
	if got := ids(o.Deps); !slices.Equal(got, want) {
		t.Fatalf("deps = %v\nwant %v", got, want)
	}
	if c := o.Deps[3]; c.Status != "rebase requested, waiting on Renovate" || len(c.Actions) != 1 || c.Actions[0].Label != "Ask again" {
		t.Errorf("rebase-requested card = %+v", c)
	}
	if steps, ok := o.Command(pre+"8", "rebase"); !ok || len(steps) != 1 || !slices.Equal(steps[0], []string{"rebase", "8"}) {
		t.Errorf("ask again 8 = %v %v", steps, ok)
	}
	if c := o.Deps[4]; c.Status != "CI failing after 2 runs" || c.Note != "" || c.Link != "https://github.com/argoproj/argo-workflows/pull/5" ||
		!slices.Equal(c.Checks, []deck.Check{{Name: "e2e"}, {Name: "Lint", Critical: true}}) {
		t.Errorf("failing card = %+v", c)
	}
	if c := o.Deps[1]; len(c.Actions) != 1 || c.Actions[0].ID != "approve-merge" || c.Actions[0].Label != "Approve and merge" {
		t.Errorf("unapproved card's actions = %+v, want just approve-and-merge", c.Actions)
	}
	steps, ok := o.Command(pre+"4", "approve-merge")
	if !ok || len(steps) != 2 || !slices.Equal(steps[0], []string{"approve", "4"}) || !slices.Equal(steps[1], []string{"merge", "4"}) {
		t.Errorf("approve-merge 4 = %v %v, want approve then merge", steps, ok)
	}
	for _, a := range []string{"approve", "merge"} {
		if _, ok := o.Command(pre+"4", a); ok {
			t.Errorf("unapproved card still offers %s on its own", a)
		}
	}
	if c := o.Deps[5]; len(c.Actions) != 0 || c.Status != "CI failing after 3 runs: needs a look" {
		t.Errorf("thrice-failed card = %+v", c)
	}
	if _, ok := o.Command(pre+"2", "approve"); ok {
		t.Error("an approved PR offers approve")
	}
}

func TestCherryPicks(t *testing.T) {
	o := deck.Build(testState(), "/bin/cherry-picker", "/home/me/cp.yaml")
	pre := "github-com-argoproj-argo-workflows-pull-"
	want := []string{pre + "100-release-3-6", pre + "101-release-3-7", pre + "100-release-3-7"}
	if got := ids(o.CherryPicks); !slices.Equal(got, want) {
		t.Fatalf("cherry-picks = %v\nwant %v", got, want)
	}
	merge := o.CherryPicks[0]
	if merge.Link != "https://github.com/argoproj/argo-workflows/pull/201" || merge.Actions[0].ID != "merge" {
		t.Errorf("merge card = %+v", merge)
	}
	if steps, _ := o.Command(merge.ID, "merge"); len(steps) != 1 || !slices.Equal(steps[0], []string{"merge", "100", "release-3.6"}) {
		t.Errorf("merge steps = %v", steps)
	}
	pick := o.CherryPicks[2]
	if len(pick.Actions) != 1 || pick.Actions[0].Dir != "/home/me" || !slices.Equal(pick.Actions[0].Command,
		[]string{"/bin/cherry-picker", "--config", "/home/me/cp.yaml", "pick", "100", "release-3.7"}) {
		t.Errorf("pick card = %+v", pick)
	}
	if _, ok := o.Command(pick.ID, "pick"); ok {
		t.Error("the daemon would run the interactive pick")
	}
}
