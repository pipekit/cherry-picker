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
func inWorktree(name, ref, newBranch string, fn func() error) error {
	dir, err := worktreeDir(name)
	if err != nil {
		return err
	}
	if _, err = os.Stat(dir); err == nil {
		return fmt.Errorf("%s already exists, probably from an earlier pick that didn't finish: finish it there, or remove it with 'git worktree remove %s'", dir, dir)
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
		fmt.Printf("   - The work so far is in %s\n", dir)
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
