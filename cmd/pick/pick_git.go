package pick

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"strings"
)

// performGitFetch fetches the latest changes from remote
func (*command) performGitFetch() error {
	slog.Info("Fetching latest changes from remote")
	cmd := exec.Command("git", "fetch", "origin")
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// deleteRemoteBranch deletes a remote branch if it exists, so a re-pick
// starts afresh (errors, such as it not existing, are ignored).
func (*command) deleteRemoteBranch(branchName string) {
	_ = exec.Command("git", "push", "origin", "--delete", branchName).Run() //nolint:gosec // Branch name is from tracked config
}

// performCherryPick executes the git cherry-pick command with AI integration for conflicts
func (pc *command) performCherryPick(sha string) error {
	slog.Info("Cherry-picking commit", "sha", sha)
	cmd := exec.Command("git", "cherry-pick", "-x", "--signoff", sha) //nolint:gosec // Commit SHA is from tracked config
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	err := cmd.Run()
	if err == nil {
		return nil
	}
	if !pc.isConflictError(err) {
		return err
	}
	slog.Warn("Cherry-pick conflicts detected, attempting AI-assisted resolution")
	return pc.finishCherryPick(sha, err)
}

// resumeCherryPick carries on a pick in a worktree an earlier run left: a
// cherry-pick still under way is finished (with the AI assistant again if
// conflicts remain), one never started is started, and a finished one is
// left for the push.
func (pc *command) resumeCherryPick(sha, base string) error {
	if cherryPickInProgress() {
		conflicts, err := pc.getConflictedFiles()
		if err != nil {
			return fmt.Errorf("failed to check for remaining conflicts: %w", err)
		}
		if len(conflicts) == 0 {
			slog.Info("Resuming: conflicts are resolved, completing the cherry-pick")
			return continueCherryPick()
		}
		slog.Info("Resuming: conflicts remain, back to the AI assistant", "conflicted_files", conflicts)
		return pc.finishCherryPick(sha, errors.New("conflicts remain"))
	}
	out, err := exec.Command("git", "rev-list", "--count", base+"..HEAD").Output() //nolint:gosec // base is origin/<branch> from tracked config
	if err != nil {
		return fmt.Errorf("checking the worktree's progress: %w", err)
	}
	if strings.TrimSpace(string(out)) == "0" {
		slog.Info("Resuming: nothing picked yet")
		return pc.performCherryPick(sha)
	}
	slog.Info("Resuming: the cherry-pick is already committed")
	return nil
}

// finishCherryPick resolves a conflicted cherry-pick with the AI assistant
// and completes it. cause is what stopped the cherry-pick.
func (pc *command) finishCherryPick(sha string, cause error) error {
	if resolveErr := pc.launchInteractiveAIAssistant(sha); resolveErr != nil {
		slog.Error("Failed to launch AI assistant", "error", resolveErr)
		fmt.Printf("   - You can resolve conflicts manually using standard Git tools\n")
		fmt.Printf("   - Run 'git cherry-pick --abort' to cancel, or resolve and 'git cherry-pick --continue'\n")
		return fmt.Errorf("cherry-pick failed and AI assistant launch failed: %w (original: %v)", resolveErr, cause)
	}

	slog.Info("AI assistant session completed")
	fmt.Println("   - Checking if cherry-pick is complete...")

	remainingConflicts, err := pc.getConflictedFiles()
	if err != nil {
		return fmt.Errorf("failed to check for remaining conflicts: %w", err)
	}
	if len(remainingConflicts) > 0 {
		slog.Warn("Files still have conflicts after AI session", "conflicted_files", remainingConflicts)
		fmt.Println("   - Resolve them, then run the same pick again to carry on")
		return fmt.Errorf("conflicts still remain after AI session")
	}

	// In a worktree, .git is a file: ask git where its state lives.
	if !cherryPickInProgress() {
		slog.Info("Cherry-pick appears to be already complete")
		return nil
	}
	return continueCherryPick()
}

func continueCherryPick() error {
	slog.Info("No conflicts remaining, completing cherry-pick commit")
	cmd := exec.Command("git", "-c", "core.editor=true", "cherry-pick", "--continue")
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("failed to complete cherry-pick: %w", err)
	}
	slog.Info("Cherry-pick completed")
	return nil
}

// pushBranch pushes a branch to origin
func (*command) pushBranch(branchName string) error {
	slog.Info("Pushing branch", "branch", branchName)
	cmd := exec.Command("git", "push", "origin", branchName) //nolint:gosec // Branch name is from tracked config
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// moveSignedOffByLinesToEnd ensures Signed-off-by lines are at the end of the commit message
func (*command) moveSignedOffByLinesToEnd() error {
	getMessageCmd := exec.Command("git", "log", "-1", "--pretty=format:%B")
	messageBytes, err := getMessageCmd.Output()
	if err != nil {
		return fmt.Errorf("failed to get commit message: %w", err)
	}

	originalMessage := strings.TrimSpace(string(messageBytes))
	if originalMessage == "" {
		return nil
	}

	lines := strings.Split(originalMessage, "\n")
	var bodyLines []string
	var signedOffByLines []string

	for _, line := range lines {
		trimmedLine := strings.TrimSpace(line)
		if strings.HasPrefix(trimmedLine, "Signed-off-by:") {
			signedOffByLines = append(signedOffByLines, line)
		} else {
			bodyLines = append(bodyLines, line)
		}
	}

	if len(signedOffByLines) == 0 {
		return nil
	}

	// Remove trailing empty lines from body
	for len(bodyLines) > 0 && strings.TrimSpace(bodyLines[len(bodyLines)-1]) == "" {
		bodyLines = bodyLines[:len(bodyLines)-1]
	}

	var newMessage strings.Builder

	for i, line := range bodyLines {
		newMessage.WriteString(line)
		if i < len(bodyLines)-1 {
			newMessage.WriteString("\n")
		}
	}

	if len(bodyLines) > 0 && len(signedOffByLines) > 0 {
		newMessage.WriteString("\n\n")
	}

	for i, line := range signedOffByLines {
		newMessage.WriteString(line)
		if i < len(signedOffByLines)-1 {
			newMessage.WriteString("\n")
		}
	}

	finalMessage := newMessage.String()

	if len(signedOffByLines) > 0 {
		slog.Info("Found Signed-off-by lines", "count", len(signedOffByLines))
		for _, line := range signedOffByLines {
			fmt.Printf("   %s\n", strings.TrimSpace(line))
		}
	}

	if finalMessage != originalMessage {
		slog.Info("Moving Signed-off-by lines to end of commit message")

		amendCmd := exec.Command("git", "commit", "--amend", "-m", finalMessage) //nolint:gosec // Commit message is from current git commit
		amendCmd.Stdout = os.Stdout
		amendCmd.Stderr = os.Stderr

		if err := amendCmd.Run(); err != nil {
			return fmt.Errorf("failed to amend commit message: %w", err)
		}
	}

	return nil
}

// getCommitInfo gets a human-readable description of a commit
func (*command) getCommitInfo(sha string) (string, error) {
	cmd := exec.Command("git", "log", "--oneline", "-1", sha) //nolint:gosec // Commit SHA is from tracked config
	output, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(output)), nil
}

// getConflictedFiles returns a list of files with merge conflicts
func (*command) getConflictedFiles() ([]string, error) {
	cmd := exec.Command("git", "diff", "--name-only", "--diff-filter=U")
	output, err := cmd.Output()
	if err != nil {
		return nil, err
	}

	files := strings.Split(strings.TrimSpace(string(output)), "\n")
	var conflictedFiles []string
	for _, file := range files {
		if file != "" {
			conflictedFiles = append(conflictedFiles, file)
		}
	}

	return conflictedFiles, nil
}

// isConflictError checks if the error is due to merge conflicts
func (*command) isConflictError(err error) bool {
	if err == nil {
		return false
	}

	if exitError, ok := err.(*exec.ExitError); ok {
		return exitError.ExitCode() == 1
	}

	return false
}

// fetchPRBranch fetches a PR's head branch using GitHub's PR ref and checks it out
func (*command) fetchPRBranch(prNumber int) error {
	localBranch := fmt.Sprintf("pr-%d", prNumber)
	refSpec := fmt.Sprintf("pull/%d/head:%s", prNumber, localBranch)

	slog.Info("Fetching PR branch", "pr", prNumber, "local_branch", localBranch)

	// Fetch into the local branch, replacing it (+), without checking it
	// out: the amend happens in a worktree.
	fetchCmd := exec.Command("git", "fetch", "origin", "+"+refSpec) //nolint:gosec // PR number is from tracked config
	fetchCmd.Stdout = os.Stdout
	fetchCmd.Stderr = os.Stderr
	if err := fetchCmd.Run(); err != nil {
		return fmt.Errorf("failed to fetch PR #%d: %w", prNumber, err)
	}

	return nil
}

// forcePushBranch force pushes a local branch to a remote branch
func (*command) forcePushBranch(localBranch, remoteBranch string) error {
	slog.Info("Force pushing branch", "local", localBranch, "remote", remoteBranch)
	refSpec := fmt.Sprintf("%s:%s", localBranch, remoteBranch)
	cmd := exec.Command("git", "push", "--force", "origin", refSpec) //nolint:gosec // Branch names are from tracked config
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// cherryPickInProgress reports whether a cherry-pick is still under way in
// the current checkout or worktree.
func cherryPickInProgress() bool {
	out, err := exec.Command("git", "rev-parse", "--git-path", "CHERRY_PICK_HEAD").Output()
	if err != nil {
		return false
	}
	_, err = os.Stat(strings.TrimSpace(string(out)))
	return err == nil
}
