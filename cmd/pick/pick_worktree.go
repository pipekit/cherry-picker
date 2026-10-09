package pick

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"regexp"
	"strings"
)

// Each pick works in a fresh git worktree, never in the checkout it's run
// from: that checkout may be someone's work in progress, and a pick checks
// out, resets and commits. The worktree sits beside the checkout, named for
// the pick, and is removed once the pick is pushed; a failed pick leaves it
// for the user to finish.

var unsafePath = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// worktreeDir is where the worktree for name goes: beside the checkout.
func worktreeDir(name string) (string, error) {
	out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return "", fmt.Errorf("finding the checkout: %w", err)
	}
	top := strings.TrimSpace(string(out))
	return top + "-" + unsafePath.ReplaceAllString(name, "-"), nil
}

// inWorktree runs fn in a new worktree at ref, named for name. newBranch,
// if set, is created there (replacing any old local branch of that name);
// otherwise ref is checked out as it is.
//
// A worktree an earlier run left (it failed, or was stopped) is resumed:
// fn runs there with resumed set, so a stuck pick can be finished by
// running it again. A directory that isn't that worktree is refused.
func inWorktree(name, ref, newBranch string, fn func(resumed bool) error) error {
	dir, err := worktreeDir(name)
	if err != nil {
		return err
	}
	if _, err = os.Stat(dir); err == nil {
		if !isOurWorktree(dir, newBranch) {
			return fmt.Errorf("%s already exists and isn't this pick's worktree: move it out of the way", dir)
		}
		fmt.Printf("Resuming the pick left in %s\n", dir)
		return runIn(dir, func() error { return fn(true) })
	}
	args := []string{"worktree", "add", dir, ref}
	if newBranch != "" {
		args = []string{"worktree", "add", "-B", newBranch, dir, ref}
	}
	slog.Info("Creating worktree", "dir", dir, "ref", ref, "branch", newBranch)
	add := exec.Command("git", args...) //nolint:gosec // ref and branch names are from tracked config
	add.Stdout, add.Stderr = os.Stdout, os.Stderr
	if err = add.Run(); err != nil {
		return fmt.Errorf("creating worktree %s: %w", dir, err)
	}

	return runIn(dir, func() error { return fn(false) })
}

// isOurWorktree reports whether dir is a worktree on branch (when set).
func isOurWorktree(dir, branch string) bool {
	out, err := exec.Command("git", "-C", dir, "rev-parse", "--abbrev-ref", "HEAD").Output() //nolint:gosec // dir is ours
	if err != nil {
		return false
	}
	return branch == "" || strings.TrimSpace(string(out)) == branch
}

// runIn runs fn in worktree dir, then removes the worktree if fn succeeded
// or keeps it (saying where) if not.
func runIn(dir string, fn func() error) error {
	home, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("finding the current directory: %w", err)
	}
	if err = os.Chdir(dir); err != nil {
		return fmt.Errorf("entering worktree %s: %w", dir, err)
	}
	ferr := fn()
	if err = os.Chdir(home); err != nil {
		return errors.Join(ferr, fmt.Errorf("leaving worktree %s: %w", dir, err))
	}
	if ferr != nil {
		fmt.Printf("   - The work so far is in %s; run the same pick again to carry on\n", dir)
		return ferr
	}
	slog.Info("Removing worktree", "dir", dir)
	rm := exec.Command("git", "worktree", "remove", dir) //nolint:gosec // dir is ours
	rm.Stdout, rm.Stderr = os.Stdout, os.Stderr
	if err = rm.Run(); err != nil {
		slog.Warn("Couldn't remove the worktree; remove it by hand", "dir", dir, "error", err)
	}
	return nil
}
