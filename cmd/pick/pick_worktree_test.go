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
	err := inWorktree("cherry-pick-1-release-1.0", "release-1.0", "cherry-pick-1-release-1.0", func(bool) error {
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

// TestResumeStoppedPick: a pick stopped mid-way (here, once its conflicts
// were resolved but before the cherry-pick was completed) carries on when
// run again, in the worktree it left, and then cleans up.
func TestResumeStoppedPick(t *testing.T) {
	dir := repo(t)
	t.Chdir(dir)
	write := func(d, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(d, "a.txt"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// main changes a.txt one way, the release branch another: a conflict.
	write(dir, "main\n")
	git(t, dir, "commit", "-q", "-am", "change a on main")
	sha := git(t, dir, "rev-parse", "HEAD")
	git(t, dir, "checkout", "-q", "release-1.0")
	write(dir, "release\n")
	git(t, dir, "commit", "-q", "-am", "change a on release")
	git(t, dir, "checkout", "-q", "my-feature")

	// First run: the cherry-pick conflicts and the run stops there.
	stopped := errors.New("stopped")
	err := inWorktree("p", "release-1.0", "p", func(bool) error {
		_ = exec.Command("git", "-c", "commit.gpgsign=false", "cherry-pick", "-x", sha).Run()
		return stopped
	})
	if !errors.Is(err, stopped) {
		t.Fatalf("first run: %v", err)
	}
	wt := dir + "-p"
	write(wt, "resolved\n")
	git(t, wt, "add", "a.txt")

	// Second run resumes: no conflicts left, so it completes the pick.
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "commit.gpgsign")
	t.Setenv("GIT_CONFIG_VALUE_0", "false")
	var resumed bool
	err = inWorktree("p", "release-1.0", "p", func(r bool) error {
		resumed = r
		return (&command{}).resumeCherryPick(sha, "release-1.0")
	})
	if err != nil || !resumed {
		t.Fatalf("second run: resumed=%v err=%v", resumed, err)
	}
	if msg := git(t, dir, "log", "-1", "--format=%B", "p"); !strings.Contains(msg, "cherry picked from commit "+sha) {
		t.Errorf("branch p's tip = %q, want the cherry-pick", msg)
	}
	if _, err = os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("worktree left after the resumed pick finished: %v", err)
	}
}

// TestInWorktreeNotOurs: a directory in the way that isn't the pick's
// worktree is refused, not touched.
func TestInWorktreeNotOurs(t *testing.T) {
	dir := repo(t)
	t.Chdir(dir)
	if err := os.MkdirAll(dir+"-p", 0o750); err != nil {
		t.Fatal(err)
	}
	err := inWorktree("p", "release-1.0", "p", func(bool) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "isn't this pick's worktree") {
		t.Errorf("err = %v", err)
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
