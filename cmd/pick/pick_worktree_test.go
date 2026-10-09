package pick

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	// Unsigned: the user's global config may sign commits with a hardware key.
	cmd := exec.Command("git", append([]string{"-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// repo is a checkout on its own feature branch with uncommitted work, and a
// release branch to pick onto.
func repo(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "checkout")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "a")
	git(t, dir, "branch", "release-1.0")
	git(t, dir, "checkout", "-q", "-b", "my-feature")
	if err := os.WriteFile(filepath.Join(dir, "wip.txt"), []byte("unsaved work\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// TestInWorktree: the work happens beside the checkout, which is left as it
// was (branch, uncommitted work); success removes the worktree.
func TestInWorktree(t *testing.T) {
	dir := repo(t)
	t.Chdir(dir)
	var ranIn, branch string
	err := inWorktree("cherry-pick-1-release-1.0", "release-1.0", "cherry-pick-1-release-1.0", func() error {
		ranIn, _ = os.Getwd()
		branch = git(t, ".", "branch", "--show-current")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	want := dir + "-cherry-pick-1-release-1.0"
	if resolved, _ := filepath.EvalSymlinks(want); ranIn != want && ranIn != resolved {
		t.Errorf("ran in %q, want %q", ranIn, want)
	}
	if branch != "cherry-pick-1-release-1.0" {
		t.Errorf("worktree branch = %q", branch)
	}
	if got := git(t, dir, "branch", "--show-current"); got != "my-feature" {
		t.Errorf("checkout moved to %q", got)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "wip.txt")); err != nil || string(b) != "unsaved work\n" {
		t.Errorf("uncommitted work = %q, %v", b, err)
	}
	if _, err := os.Stat(want); !os.IsNotExist(err) {
		t.Errorf("worktree left after success: %v", err)
	}
	if cwd, _ := os.Getwd(); filepath.Base(cwd) != "checkout" {
		t.Errorf("cwd after = %q", cwd)
	}
}

// TestInWorktreeFailure: a failed pick keeps its worktree, and a second
// try refuses rather than delete it.
func TestInWorktreeFailure(t *testing.T) {
	dir := repo(t)
	t.Chdir(dir)
	boom := errors.New("conflicts remain")
	if err := inWorktree("p", "release-1.0", "p", func() error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(dir + "-p"); err != nil {
		t.Fatalf("worktree gone after a failure: %v", err)
	}
	err := inWorktree("p", "release-1.0", "p", func() error { return nil })
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("second try: %v", err)
	}
}

func TestAssistantArgs(t *testing.T) {
	if got := assistantArgs("claude", "fix it"); len(got) != 1 || got[0] != "fix it" {
		t.Errorf("claude args = %q", got)
	}
	if got := assistantArgs("/home/me/.nix-profile/bin/claude", "fix it"); len(got) != 1 {
		t.Errorf("claude by path args = %q", got)
	}
	if got := assistantArgs("cursor-agent", "fix it"); got != nil {
		t.Errorf("cursor-agent args = %q, want the copy-and-paste flow", got)
	}
}
