package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alan/cherry-picker/internal/deck"
)

// fakeExe writes a stand-in for cherry-picker that logs each run's
// arguments, and fails when its subcommand is fail. It returns the script
// and its log.
func fakeExe(t *testing.T, fail string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "runs")
	exe := filepath.Join(dir, "cherry-picker")
	script := "#!/usr/bin/env bash\n" +
		"shift 2\n" + // --config <file>
		`echo "$*" >> "` + log + "\"\n" +
		`if [ "$1" = "` + fail + `" ]; then echo "not allowed: $1" >&2; exit 1; fi` + "\n"
	if err := os.WriteFile(exe, []byte(script), 0o755); err != nil { //nolint:gosec // G306: a test script, run by the test
		t.Fatal(err)
	}
	return exe, log
}

func runs(t *testing.T, log string) string {
	t.Helper()
	b, err := os.ReadFile(log) //nolint:gosec // G304: the test's own temp file
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

// TestRunSteps: an action's steps run in order, and a failed step stops
// the rest: a failed approval never goes on to merge.
func TestRunSteps(t *testing.T) {
	steps := deck.Steps{{"approve", "4"}, {"merge", "4"}}
	cl := deck.Claim{CardID: "card", Action: "approve-merge"}
	d := &deckLink{configFile: "/tmp/cp.yaml", failures: map[string]failure{}}

	exe, log := fakeExe(t, "none")
	if err := d.runSteps(context.Background(), exe, cl, steps); err != nil {
		t.Fatal(err)
	}
	if got := runs(t, log); got != "approve 4\nmerge 4" {
		t.Errorf("runs = %q, want approve then merge", got)
	}

	exe, log = fakeExe(t, "approve")
	err := d.runSteps(context.Background(), exe, cl, steps)
	if err == nil || !strings.Contains(err.Error(), "approve: not allowed: approve") {
		t.Errorf("err = %v, want the failed approval", err)
	}
	if got := runs(t, log); got != "approve 4" {
		t.Errorf("runs = %q, want approve only", got)
	}
}
