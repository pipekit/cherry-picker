// Package deck offers cherry-picker's work to a Today deck server (an MCP
// server with sync and claim_actions tools) as cards, and carries out the
// actions pressed on them. It syncs two sources: cherry-picks and
// dependency PRs. Each card lists only what needs a person now, with the
// actions the status command would suggest.
package deck

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/alan/cherry-picker/cmd"
	"github.com/alan/cherry-picker/internal/depmerger"
	"github.com/alan/cherry-picker/internal/state"
	"github.com/alan/cherry-picker/internal/types"
)

// Source names on the deck.
const (
	CherryPickSource = "cherry-picks"
	DepsSource       = "deps"
)

// Card is a card offered to the deck (its NewCard).
type Card struct {
	ID      string   `json:"id"`
	Title   string   `json:"title"`
	Kind    string   `json:"kind"`
	Effort  string   `json:"effort,omitempty"`
	Note    string   `json:"note,omitempty"`
	Link    string   `json:"link,omitempty"`
	Status  string   `json:"status,omitempty"`
	Actions []Action `json:"actions,omitempty"`
	Checks  []Check  `json:"checks,omitempty"`
}

// Check is a failing CI check. A critical one (lint, a build, codegen)
// won't pass by re-running, so the deck shows it in red.
type Check struct {
	Name     string `json:"name"`
	Critical bool   `json:"critical,omitempty"`
}

// Action is a button on a card. One with a Command is interactive: the
// user runs it at a terminal (the deck's TUI does this) rather than the
// daemon.
type Action struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	// Dir is where an interactive command must run: pick works on the git
	// checkout it starts in, so it's the checkout cherry-picker's state
	// lives in, never a guess.
	Dir     string   `json:"dir,omitempty"`
	Command []string `json:"command,omitempty"`
}

// Offers are both sources' current offers, plus the cherry-picker
// invocations that carry out each non-interactive action.
type Offers struct {
	commands    map[string]map[string]Steps
	CherryPicks []Card
	Deps        []Card
}

// Steps are the cherry-picker invocations that carry out one action, run
// in order until one fails, e.g. [["approve", "123"], ["merge", "123"]].
type Steps [][]string

// Command returns the steps for an action pressed on a card.
func (o Offers) Command(cardID, action string) (Steps, bool) {
	steps, ok := o.commands[cardID][action]
	return steps, ok
}

func (o *Offers) add(list *[]Card, c Card, commands map[string]Steps) {
	*list = append(*list, c)
	if len(commands) > 0 {
		if o.commands == nil {
			o.commands = map[string]map[string]Steps{}
		}
		o.commands[c.ID] = commands
	}
}

// Build makes the offers from cherry-picker's state. exe and configFile
// make the interactive pick command runnable from anywhere.
func Build(st *state.Config, exe, configFile string) Offers {
	var o Offers
	buildDeps(&o, st)
	buildCherryPicks(&o, st, exe, configFile)
	return o
}

func prURL(st *state.Config, n int) string {
	return fmt.Sprintf("https://github.com/%s/%s/pull/%d", st.Org, st.Repo, n)
}

var slugRun = regexp.MustCompile(`[^a-z0-9]+`)

// slug is the deck's id for a link: lowercase, runs of anything else as
// dashes, without the scheme.
func slug(link string) string {
	s := strings.TrimPrefix(strings.ToLower(link), "https://")
	return strings.Trim(slugRun.ReplaceAllString(s, "-"), "-")
}

func failingChecks(checks []string) []Check {
	out := make([]Check, 0, len(checks))
	for _, name := range checks {
		out = append(out, Check{Name: name, Critical: types.IsCriticalCheck(name)})
	}
	return out
}

// maxRetries is how many CI runs a dependency PR gets before its card
// stops offering another re-run and asks for a look instead.
const maxRetries = 3

// depRank orders dependency cards: merges first, then approve-and-merges,
// rebases and CI re-runs.
func depRank(c Card) int {
	if len(c.Actions) == 0 {
		return 9
	}
	return map[string]int{"merge": 0, "approve-merge": 1, "rebase": 2, "retry": 3}[c.Actions[0].ID]
}

func buildDeps(o *Offers, st *state.Config) {
	prs := slices.Clone(st.Dependencies.TrackedPRs)
	slices.SortFunc(prs, func(a, b depmerger.TrackedPR) int { return a.Number - b.Number })
	var cards []Card
	cmds := map[string]map[string]Steps{}
	for _, pr := range prs {
		if pr.Merged {
			continue
		}
		n := strconv.Itoa(pr.Number)
		c := Card{
			ID: slug(prURL(st, pr.Number)), Title: fmt.Sprintf("Dependency #%d: %s", pr.Number, pr.Title),
			Kind: "oss", Effort: "light", Link: prURL(st, pr.Number),
		}
		switch {
		case pr.CIStatus == depmerger.CIStatusPassing && pr.HasConflicts() && pr.RebaseRequested:
			// Asked already, and Renovate hasn't acted: asking again unticks
			// and re-ticks its box, so it runs again.
			c.Status = "rebase requested, waiting on Renovate"
			c.Actions = []Action{{ID: "rebase", Label: "Ask again"}}
			cmds[c.ID] = map[string]Steps{"rebase": {{"rebase", n}}}
		case pr.CIStatus == depmerger.CIStatusPassing && pr.HasConflicts():
			c.Status = "merge conflicts"
			c.Actions = []Action{{ID: "rebase", Label: "Ask Renovate to rebase"}}
			cmds[c.ID] = map[string]Steps{"rebase": {{"rebase", n}}}
		case pr.CIStatus == depmerger.CIStatusPassing && pr.Approved:
			c.Status = "approved, CI passing"
			c.Actions = []Action{{ID: "merge", Label: "Merge it"}}
			cmds[c.ID] = map[string]Steps{"merge": {{"merge", n}}}
		case pr.CIStatus == depmerger.CIStatusPassing:
			c.Status = "CI passing"
			// Merging needs an approval: one press does both, approving
			// then merging, and merge still checks CI is green first.
			c.Actions = []Action{{ID: "approve-merge", Label: "Approve and merge"}}
			cmds[c.ID] = map[string]Steps{"approve-merge": {{"approve", n}, {"merge", n}}}
		case pr.CIStatus == depmerger.CIStatusFailing && pr.RunAttempt >= maxRetries:
			// Re-running again won't help: it's work, not a button.
			c.Status = fmt.Sprintf("CI failing after %d runs: needs a look", pr.RunAttempt)
			c.Checks = failingChecks(pr.FailingChecks)
			c.Effort = "medium"
		case pr.CIStatus == depmerger.CIStatusFailing:
			c.Status = "CI failing"
			if pr.RunAttempt > 1 {
				c.Status = fmt.Sprintf("CI failing after %d runs", pr.RunAttempt)
			}
			c.Checks = failingChecks(pr.FailingChecks)
			c.Actions = []Action{{ID: "retry", Label: "Re-run CI"}}
			cmds[c.ID] = map[string]Steps{"retry": {{"retry", n}}}
		default:
			continue // CI running or unknown: nothing to do yet
		}
		cards = append(cards, c)
	}
	slices.SortStableFunc(cards, func(a, b Card) int { return depRank(a) - depRank(b) })
	for _, c := range cards {
		o.add(&o.Deps, c, cmds[c.ID])
	}
}

func buildCherryPicks(o *Offers, st *state.Config, exe, configFile string) {
	prs := slices.Clone(st.CherryPicks.TrackedPRs)
	slices.SortFunc(prs, func(a, b cmd.TrackedPR) int { return a.Number - b.Number })
	var quick, manual []Card
	cmds := map[string]map[string]Steps{}
	for _, pr := range prs {
		branches := make([]string, 0, len(pr.Branches))
		for b := range pr.Branches {
			branches = append(branches, b)
		}
		slices.Sort(branches)
		for _, branch := range branches {
			bs := pr.Branches[branch]
			id := slug(prURL(st, pr.Number)) + "-" + slug(branch)
			n := strconv.Itoa(pr.Number)
			switch {
			case bs.Status == cmd.BranchStatusFailed:
				c := Card{
					ID: id, Title: fmt.Sprintf("Cherry-pick #%d to %s: %s", pr.Number, branch, pr.Title),
					Kind: "oss", Effort: "medium", Link: prURL(st, pr.Number), Status: "the bot couldn't cherry-pick it",
					Actions: []Action{{ID: "pick", Label: "Pick it with AI help", Dir: filepath.Dir(configFile),
						Command: []string{exe, "--config", configFile, "pick", n, branch}}},
				}
				if bs.PR != nil && bs.PR.Number != 0 {
					c.Status = fmt.Sprintf("cherry-pick PR #%d was closed without merging", bs.PR.Number)
				}
				manual = append(manual, c)
			case bs.Status == cmd.BranchStatusPicked && bs.PR != nil:
				c := Card{
					ID: id, Title: fmt.Sprintf("Cherry-pick #%d to %s: %s", pr.Number, branch, pr.Title),
					Kind: "oss", Effort: "light", Link: prURL(st, bs.PR.Number),
				}
				switch bs.PR.CIStatus {
				case cmd.CIStatusPassing:
					c.Status = fmt.Sprintf("#%d CI passing", bs.PR.Number)
					c.Actions = []Action{{ID: "merge", Label: "Merge it"}}
					cmds[id] = map[string]Steps{"merge": {{"merge", n, branch}}}
				case cmd.CIStatusFailing:
					c.Status = fmt.Sprintf("#%d CI failing", bs.PR.Number)
					c.Checks = failingChecks(bs.PR.FailingChecks)
					c.Actions = []Action{{ID: "retry", Label: "Re-run CI"}}
					cmds[id] = map[string]Steps{"retry": {{"retry", n, branch}}}
				case cmd.CIStatusPending, cmd.CIStatusUnknown:
					continue // CI running or unknown: nothing to do yet
				}
				quick = append(quick, c)
			}
		}
	}
	// Merges first, then CI re-runs, then picks needing a person.
	slices.SortStableFunc(quick, func(a, b Card) int { return depRank(a) - depRank(b) })
	for _, c := range append(quick, manual...) {
		o.add(&o.CherryPicks, c, cmds[c.ID])
	}
}
