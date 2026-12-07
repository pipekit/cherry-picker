# Cherry Picker & Dep Merger

This repository contains two CLI tools for managing GitHub PRs:

1. **cherry-picker**: Manages cherry-picks across release branches with AI-assisted conflict resolution
2. **dep-merger**: Manages dependency PRs (those with `type/dependencies` label) with retry and merge operations

---

# Cherry Picker

A CLI tool for managing cherry-picks across GitHub repositories using a YAML configuration file to track state.

It is currently highly opinionated and only supports GitHub repositories.
* It uses cursor-agent for AI-assisted conflict resolution.
* It uses semantic versioning for target branches.
* It expects squash merges for PRs.

My use case is to cherry-pick PRs from the main branch to release branches for argoproj/argo-workflows.

I'm open to contributions to make it more flexible and support other versioning schemes and repositories.

## Installation

Build the tool from source:

```bash
make cherry-picker
```

Or run all checks and build:

```bash
make all
```

This will format the code, run tests, and build the binary.

## GitHub Authentication

This tool authenticates with your [GitHub CLI](https://cli.github.com/) login. There is no token flag or environment variable: every command asks `gh auth token` for the active login's token, and `GITHUB_TOKEN`/`GH_TOKEN` in the environment are ignored.

```bash
gh auth login
```

### Required Scopes

The `gh` OAuth token needs the `repo` scope, which covers everything the tool does (reading and merging PRs, creating cherry-pick PRs, re-running workflows, commenting on tracker issues). The default `gh auth login` grants it. Check with:

```bash
gh auth status
```

If `repo` is missing, add it with `gh auth refresh --scopes repo`.

### Troubleshooting Merge Failures

If merges fail with permission errors:

1. **Check the login**: `gh auth status` should show an active account with the `repo` scope
2. **Verify Branch Protection**: Repository branch protection rules may block API merges while allowing UI merges
3. **Organization SSO**: Organizations using SAML SSO require the `gh` token to be authorised for the org (`gh auth refresh` will prompt)

**Common Error**: `403 Forbidden` or `merge not allowed` usually indicates the login lacks push access to the repository.

## Usage

### Initialize Configuration

Create a new `cherry-picks.yaml` configuration file:

```bash
./cherry-picker config --org myorg --repo myrepo --ai-assistant cursor-agent
```

This creates a configuration file with the default source branch set to `main` and configures the AI assistant for conflict resolution.

#### AI Assistant Configuration

The `--ai-assistant` flag is **required** and specifies which command-line AI tool to use for interactive conflict resolution. Supported options:

- **cursor-agent**: Anthropic's Cursor AI agent CLI
- **claude**: Anthropic's Claude CLI

See the [AI Assistant Setup](#ai-assistant-setup) section below for installation and configuration details.

### Fetch New PRs

Fetch merged PRs from GitHub that have cherry-pick labels:

```bash
./cherry-picker fetch
```

This command will:

- Fetch merged PRs to the source branch since the last fetch date (or 30 days ago for first run)
- Only include PRs with `cherry-pick/*` labels (e.g., `cherry-pick/3.6` for release-3.6)
- Check PR comments for bot-created cherry-pick PRs and failures (e.g., argo-cd-cherry-pick-bot)
- Automatically add PRs to tracking with status:
  - **pending**: Bot hasn't attempted cherry-pick yet (label exists but no bot action)
  - **failed**: Bot attempted cherry-pick but failed (e.g., due to conflicts), or the cherry-pick PR was closed without merging
  - **picked**: Bot successfully created cherry-pick PR
  - **merged**: Cherry-pick PR has been merged
- Revert a branch to **failed** when its cherry-pick PR is closed without merging; removing the cherry-pick label then drops the branch (and the PR once no branches remain)
- Update the last fetch date

### Cherry-Pick PRs (AI-Assisted)

Cherry-pick PRs that the automated bot couldn't handle due to conflicts:

```bash
./cherry-picker pick 123 release-1.0
./cherry-picker pick 123  # Pick to all failed branches
```

This command handles cherry-picks that failed with the automated bot. It will:

- **Requirement**: PR must have `failed` status for the target branch
- Create a new branch (`cherry-pick-<prnum>-<target>`)
- Perform `git cherry-pick -x` with AI-assisted conflict resolution
- Push the branch and create a cherry-pick PR
- Update the configuration with the new PR details

**Note:** This command only works on PRs with `failed` status, meaning the bot attempted cherry-pick but failed (usually due to conflicts). PRs with `pending` status haven't been attempted by the bot yet and should wait for the bot to try first.

### Amend Existing Cherry-Pick PRs

Use `--force` to amend an existing bot-created cherry-pick PR that needs manual fixes:

```bash
./cherry-picker pick 123 release-1.0 --force
./cherry-picker pick 123 --force  # Amend all picked branches
```

This is useful when:
- CI is failing on a bot-created PR and needs code fixes
- Reviewers requested changes to the cherry-pick
- The bot's cherry-pick was incorrect and needs manual correction

The `--force` flag will:

- **Requirement**: PR must have `picked` status with an existing cherry-pick PR
- Fetch the existing PR branch from GitHub
- Launch AI assistant to help make amendments
- Force push to update the existing PR (CI will re-run)

### Retry Failed CI

Retry failed CI workflows for picked PRs:

```bash
./cherry-picker retry 123 release-1.0  # Retry specific branch
./cherry-picker retry 123              # Retry all branches with failed CI
```

### Merge PRs

Squash and merge picked PRs with passing CI:

```bash
./cherry-picker merge 123 release-1.0  # Merge specific branch
./cherry-picker merge 123              # Merge all eligible branches
```

This command performs a **squash merge** by default, combining all commits in the PR into a single commit. This matches the "Squash and merge" button in the GitHub UI and works with repositories that have merge commits disabled.

### Check Status

View the current status of all tracked PRs:

```bash
./cherry-picker status
```

### Generate Summary

Generate a development progress summary for a target branch:

```bash
./cherry-picker summary release-1.0
```

This command will:

- Query GitHub for commits to the specified target branch since the last release
- Generate markdown output showing cherry-picked PRs and their status
- Include in-progress items (picked but not yet merged)
- Determine the next patch version based on existing tags

### Check Status

View the current status of all tracked PRs:

```bash
./cherry-picker status
```

This command will:

- Show all tracked PRs and their status across branches
- Display pending (⏳), picked (✅/🔄), merged (✅) states
- **Fetch PR details from GitHub**:
  - PR title and GitHub URL
  - Merge status (✅ merged / ❌ not merged)
  - CI status (✅ passing / ❌ failing / 🔄 pending / ❓ unknown)
- **Show contextual commands** directly under each branch status:
  - **Pending branches**: `pick` command
  - **Picked branches with failing CI**: `retry` command
  - **Picked branches with passing CI**: `merge` command
- Provide a summary of total pending and completed picks

#### Example Output

```bash
Cherry-pick status for myorg/myrepo (source: main)

Fix critical bug (https://github.com/myorg/myrepo/pull/123)
  release-1.0    : ⏳ pending (bot hasn't attempted)
  release-2.0    : ❌ failed (bot couldn't cherry-pick)
                   💡 ./cherry-picker pick 123 release-2.0
  release-3.0    : 🔄 picked (https://github.com/myorg/myrepo/pull/456)
                   Fix critical bug (cherry-pick release-3.0) [❌ CI failing]
                   💡 ./cherry-picker retry 123 release-3.0

Add new feature (https://github.com/myorg/myrepo/pull/125)
  release-1.0    : ✅ picked (https://github.com/myorg/myrepo/pull/457)
                   Add new feature (cherry-pick release-1.0) [✅ CI passing]
                   💡 ./cherry-picker merge 125 release-1.0
  release-2.0    : ✅ merged

Summary: 2 PR(s), 1 pending, 1 failed, 3 completed (2 picked, 1 merged)
```

## Command Reference

### config

Initialize or update configuration:

- `--org, -o`: GitHub organization or username (auto-detected from git if available)
- `--repo, -r`: GitHub repository name (auto-detected from git if available)  
- `--source-branch, -s`: Source branch name (auto-detected from git if available, defaults to "main")
- `--ai-assistant, -a`: **Required.** AI assistant command for conflict resolution (e.g., "cursor-agent", "claude")
- `--config, -c`: Configuration file path (default: "cherry-picks.yaml")

Target branches are automatically determined from `cherry-pick/*` labels on PRs.

### fetch

Fetch merged PRs with cherry-pick labels:

- `--config, -c`: Configuration file path (default: "cherry-picks.yaml")
- `--since, -s`: Fetch PRs since this date (YYYY-MM-DD), defaults to last fetch date

PRs are automatically added based on their `cherry-pick/*` labels. For example, a PR with label `cherry-pick/3.6` will be tracked for branch `release-3.6`.

### pick

AI-assisted cherry-pick for PRs that bots couldn't handle:

- `--config, -c`: Configuration file path (default: "cherry-picks.yaml")
- `--force`: Amend an existing bot-created cherry-pick PR instead of creating a new one

**Normal mode** (without `--force`): For PRs with `failed` status. Creates a new cherry-pick branch and PR with AI-assisted conflict resolution.

**Force mode** (with `--force`): For PRs with `picked` status. Fetches the existing PR branch, allows AI-assisted amendments, and force pushes to update the existing PR.

### retry

Retry failed CI workflows:

- `--config, -c`: Configuration file path (default: "cherry-picks.yaml")

### merge

Squash and merge picked PRs:

- `--config, -c`: Configuration file path (default: "cherry-picks.yaml")

### status

View current status of tracked PRs:

- `--config, -c`: Configuration file path (default: "cherry-picks.yaml")

### summary

Generate development progress summary for a target branch:

- `--config, -c`: Configuration file path (default: "cherry-picks.yaml")

#### Examples

Initialize with custom source branch:

```bash
./cherry-picker config --org myorg --repo myrepo --source-branch develop --ai-assistant cursor-agent
```

Initialize with custom config file and claude CLI:

```bash
./cherry-picker config --config my-picks.yaml --org myorg --repo myrepo --ai-assistant claude
```

Fetch PRs since a specific date:

```bash
./cherry-picker fetch --since 2024-01-01
```

## AI Assistant Setup

Cherry-picker requires an AI assistant CLI tool for interactive conflict resolution. You must configure one during initialization.

### Option 1: cursor-agent (Anthropic Cursor Agent)

Install cursor-agent:

```bash
# Install via npm
npm install -g @anthropic-ai/cursor-agent

# Login (required for first-time use)
cursor-agent login
```

Configure cherry-picker to use cursor-agent:

```bash
./cherry-picker config --ai-assistant cursor-agent
```

**Documentation**: https://docs.cursor.com/agent

### Option 2: claude (Anthropic Claude CLI)

Install claude CLI:

```bash
# Install via npm
npm install -g @anthropic-ai/claude-cli

# Login (required for first-time use)
claude login
```

Configure cherry-picker to use claude:

```bash
./cherry-picker config --ai-assistant claude
```

**Documentation**: https://docs.anthropic.com/claude/docs/claude-cli

### Using a Custom AI Assistant

You can configure any command-line tool that provides an interactive session:

```bash
./cherry-picker config --ai-assistant "your-custom-ai-tool"
```

The tool will be launched with stdin/stdout connected for interactive conflict resolution.

## AI-Assisted Conflict Resolution

When a cherry-pick encounters merge conflicts, the tool launches an interactive AI session to help you resolve them:

### How It Works

1. **Automatic Detection**: When `git cherry-pick` fails due to conflicts, the tool detects this automatically
2. **Initial Context**: Sends a detailed prompt to the AI about the specific conflicts and cherry-pick context
3. **Interactive Handover**: After providing context, you take control of the conversation
4. **Guided Resolution**: Work with the AI to understand and resolve conflicts step-by-step
5. **User Decision**: After the AI session, you decide whether to proceed with the cherry-pick

### Interactive Benefits

The initial context + interactive approach gives you:
- **Informed AI**: AI starts with full context about the cherry-pick and conflicts
- **Direct Communication**: Ask specific questions and guide the resolution
- **Educational Value**: Learn why conflicts occurred and how to resolve them  
- **Flexible Approach**: Guide the AI toward your preferred resolution strategy
- **Real-time Feedback**: See and approve changes before they're applied

### Requirements

- **AI Assistant configured**: Set via `--ai-assistant` flag during `config` command
- **Authentication**: Run `<ai-tool> login` to authenticate (e.g., `cursor-agent login` or `claude login`)
- **Git Context**: The AI can see your repository state and conflicted files

### Example Workflow

```bash
# When conflicts occur during cherry-pick:
./cherry-picker pick 123 release-1.0

# Output:
🎯 Cherry-pick PR #123: Fix critical bug to branch: release-1.0
⚠️  Cherry-pick conflicts detected. Attempting Cursor AI-assisted resolution...
📋 Found 2 conflicted file(s): [src/main.go src/config.go]
🤖 Launching cursor-agent with initial context...
💡 Starting AI session with conflict context, then handing control to you.
   - The AI will receive details about the cherry-pick conflicts
   - You can then guide the resolution process
   - Exit the agent when you're satisfied with the resolution

🎯 Sending initial context to AI...

# AI receives this context automatically:
# "I need help resolving cherry-pick conflicts. Here's the situation:
# 
# **Cherry-pick Context:**
# - Attempting to cherry-pick: 448c492 Fix critical bug
# - Number of conflicted files: 2
# - Conflicted files: [src/main.go src/config.go]
# 
# Please start by examining the conflicted files and let me know what you see."

# Then you take control of the conversation:
# > "What conflicts do you see in main.go?"
# > "Can you resolve the conflicts in config.go first?"
# > "Please make the changes to merge both approaches"

# After you exit the cursor-agent session:
🔍 Cursor-agent session completed.
   - Assuming conflicts have been resolved during the AI session
   - Checking if cherry-pick is complete...
🎯 No conflicts remaining. Completing cherry-pick commit...
✅ Cherry-pick completed with AI-assisted conflict resolution
```

### Post-Session Workflow

After the interactive cursor-agent session, the tool automatically:

1. **Checks for remaining conflicts**: Verifies no conflict markers remain in files
2. **Detects completion status**: Checks if the AI already completed the cherry-pick
3. **Completes the commit**: Runs `git cherry-pick --continue` if needed
4. **Proceeds with PR creation**: Continues with pushing the branch and creating the PR

If conflicts still remain after the AI session:
- The tool will list the problematic files
- You'll need to resolve them manually and run `git cherry-pick --continue`
- Or run `git cherry-pick --abort` to cancel

### Interactive Session Tips

For effective AI conflict resolution:

- **Be Specific**: Ask for help with particular files or conflict types
- **Explain Context**: Tell the AI about the purpose of the changes being cherry-picked  
- **Review Changes**: Check each file as the AI modifies it
- **Ask Questions**: Use the AI to understand why conflicts occurred
- **Iterate**: Work through complex conflicts step-by-step with the AI

### Fallback Behavior

When the interactive AI session encounters issues:

1. **Session Failure**: If the configured AI assistant fails to launch, you'll get clear instructions for manual resolution
2. **User Control**: You can exit the AI session at any time and handle conflicts manually
3. **Git State**: Cherry-pick remains in progress, allowing you to continue with standard Git tools
4. **No Automated Changes**: The interactive approach doesn't make changes without your approval

If the AI assistant is not available, the cherry-pick process will abort with a clear error message:

**Example failure output:**
```bash
❌ Failed to launch AI assistant: exec: "cursor-agent": executable file not found in $PATH
   - You can resolve conflicts manually using standard Git tools
   - Run 'git cherry-pick --abort' to cancel, or resolve and 'git cherry-pick --continue'
```

**If AI assistant is not configured:**
```bash
❌ Failed to launch AI assistant: AI assistant command not configured. Set it using: cherry-picker config --ai-assistant <command>
```

## Configuration File

The `cherry-picks.yaml` file stores the repository configuration and tracked PRs:

```yaml
org: myorg
repo: myrepo
source_branch: main
ai_assistant_command: cursor-agent
last_fetch_date: 2024-01-15T10:30:00Z
tracked_prs:
  - number: 123
    title: "Fix critical bug"
    branches:
      release-1.0:
        status: pending  # Bot hasn't attempted yet
      release-2.0:
        status: failed   # Bot tried but failed (conflicts)
      release-3.0:
        status: merged   # Successfully cherry-picked and merged
        pr:
          number: 456
          title: "Fix critical bug (cherry-pick release-3.0)"
          ci_status: "passing"
  - number: 124
    title: "Add new feature"
    branches:
      release-1.0:
        status: picked  # Bot successfully created PR, waiting for merge
        pr:
          number: 457
          title: "Add new feature (cherry-pick release-1.0)"
          ci_status: "passing"
```

### PR Status Tracking

Each tracked PR has per-branch status tracking:

- **number**: Original PR number
- **title**: PR title (fetched from GitHub)
- **branches**: Map of target branch names to their status:
  - **status**: One of:
    - `pending`: Bot hasn't attempted cherry-pick yet
    - `failed`: Bot attempted but failed (usually conflicts), or the cherry-pick PR was closed without merging - use `pick` command
    - `picked`: Bot successfully created cherry-pick PR - use `pick --force` to amend
    - `merged`: Cherry-pick PR has been merged
  - **pr**: Details of the cherry-pick PR (when status is `picked` or `merged`; for `failed`, the cherry-pick PR that was closed without merging):
    - **number**: Cherry-pick PR number
    - **title**: Cherry-pick PR title
    - **ci_status**: CI status (`passing`, `failing`, `pending`, `unknown`)

---

# Dep Merger

A CLI tool for managing dependency PRs on GitHub repositories. It tracks PRs with the `type/dependencies` label and provides commands to retry failed CI and merge PRs with passing CI.

## Key Differences from Cherry Picker

| Aspect | Cherry Picker | Dep Merger |
|--------|---------------|------------|
| Label | `cherry-pick/*` | `type/dependencies` |
| DCO checks | Filtered out (ignored) | **Must pass** |
| PR type | Merged PRs needing cherry-pick | **Open PRs** to merge |
| AI assistant | Required for conflicts | Not needed |
| Branch tracking | Per-branch status | Single PR status |

## Installation

Build the tool from source:

```bash
make dep-merger
```

Or build both tools:

```bash
make build
```

## Usage

### Initialize Configuration

Create a new `dep-merger.yaml` configuration file:

```bash
./dep-merger config --org myorg --repo myrepo
```

When run from a git repository, org and repo are auto-detected from the git remote.

### Fetch Dependency PRs

Fetch open PRs with the `type/dependencies` label from GitHub:

```bash
./cherry-picker fetch
```

This command will:
- Search for open PRs with the `type/dependencies` label
- Add new PRs to tracking with their CI status
- Update CI status for already tracked PRs
- Mark PRs as merged if they were merged externally, and drop PRs that were closed without merging (or lost the label)

### Check Status

View the current status of all tracked dependency PRs:

```bash
./dep-merger status
```

Example output:

```
Dependency PR status for myorg/myrepo

Bump golang.org/x/net from 0.17.0 to 0.23.0 (https://github.com/myorg/myrepo/pull/123)
  Status: ✅ CI passing
  💡 ./dep-merger merge 123

Bump github.com/stretchr/testify from 1.8.4 to 1.9.0 (https://github.com/myorg/myrepo/pull/124)
  Status: ❌ CI failing [run attempt 2]
  💡 ./dep-merger retry 124

Bump actions/checkout from 3 to 4 (https://github.com/myorg/myrepo/pull/125)
  Status: 🔄 CI pending

Summary: 3 PR(s) - 1 passing, 1 failing, 1 pending, 0 merged
```

Options:
- `--fetch`: Fetch latest data from GitHub before showing status
- `--show-merged`: Include merged PRs in the output

### Retry Failed CI

Retry failed CI workflows for dependency PRs:

```bash
./dep-merger retry 123        # Retry specific PR
./dep-merger retry            # Retry all PRs with failing CI
```

### Merge PRs

Squash and merge dependency PRs with passing CI:

```bash
./dep-merger merge 123        # Merge specific PR
./dep-merger merge            # Merge all PRs with passing CI
```

PRs known to have merge conflicts are skipped; rebase them first.

### Rebase Conflicted PRs

Mergeability is tracked for otherwise-mergeable PRs (open, CI passing) during
fetch. When such a PR has merge conflicts, ask Renovate to rebase it by
ticking the rebase/retry checkbox in the PR body:

```bash
./dep-merger rebase 123       # Request a rebase of a specific PR
./dep-merger rebase           # Rebase all PRs known to have merge conflicts
```

## Command Reference

### config

Initialize or update configuration:

- `--org, -o`: GitHub organization or username (auto-detected from git)
- `--repo, -r`: GitHub repository name (auto-detected from git)
- `--config, -c`: Configuration file path (default: "dep-merger.yaml")

### fetch

Fetch open dependency PRs from GitHub:

- `--config, -c`: Configuration file path (default: "dep-merger.yaml")

### status

View current status of tracked PRs:

- `--config, -c`: Configuration file path (default: "dep-merger.yaml")
- `--fetch`: Fetch latest data before showing status
- `--show-merged`: Show PRs that have been merged

### retry

Retry failed CI workflows:

- `--config, -c`: Configuration file path (default: "dep-merger.yaml")

### merge

Squash and merge PRs with passing CI:

- `--config, -c`: Configuration file path (default: "dep-merger.yaml")

### rebase

Ask Renovate to rebase conflicted PRs by ticking its rebase/retry checkbox:

- `--config, -c`: Configuration file path (default: "dep-merger.yaml")

## Configuration File

The `dep-merger.yaml` file stores the repository configuration and tracked PRs:

```yaml
org: myorg
repo: myrepo
last_fetch_date: 2024-01-15T10:30:00Z
tracked_prs:
  - number: 123
    title: "Bump golang.org/x/net from 0.17.0 to 0.23.0"
    ci_status: passing
    run_attempt: 1
    merged: false
  - number: 124
    title: "Bump github.com/stretchr/testify from 1.8.4 to 1.9.0"
    ci_status: failing
    run_attempt: 2
    merged: false
  - number: 125
    title: "Bump actions/checkout from 3 to 4"
    ci_status: pending
    merged: false
```

### PR Fields

- **number**: PR number
- **title**: PR title
- **ci_status**: Current CI status (`passing`, `failing`, `pending`, `unknown`)
- **run_attempt**: Number of CI run attempts (increments with each retry)
- **merged**: Whether the PR has been merged

## Typical Workflow

```bash
# 1. Initialize (once per repository)
./dep-merger config

# 2. Fetch dependency PRs
./dep-merger fetch

# 3. Check status and see what needs attention
./dep-merger status

# 4. Retry any failing CI
./dep-merger retry

# 5. Wait for CI to pass, then merge
./dep-merger merge

# 6. Repeat steps 2-5 as new dependency PRs arrive
```

---

## Development

Run all checks (format, vet, test):

```bash
make check
```

Build both binaries:

```bash
make build
```

Build individual binaries:

```bash
make cherry-picker
make dep-merger
```

Clean build artifacts:

```bash
make clean
```

## Help and support

### Argo Workflows support

[Pipekit](https://pipekit.io/?utm_campaign=cherry-picker) employs maintainers of Argo Workflows, including a project lead maintainer (see the [Argo maintainers list](https://github.com/argoproj/argoproj/blob/main/MAINTAINERS.md)).
Our team provides professional support for companies running Argo Workflows: we help platform teams tune pipeline performance, fix upstream bugs, and make faster technical decisions.
Learn more at [pipekit.io/services](https://pipekit.io/services?utm_campaign=cherry-picker).

For the open source project:

* [Argo Workflows documentation](https://argo-workflows.readthedocs.io/)
* [Argo Workflows on GitHub](https://github.com/argoproj/argo-workflows)
* [Join the Argo Slack](https://argoproj.github.io/community/join-slack)

### About Pipekit

Pipekit is the control plane for Argo Workflows.
Platform teams use Pipekit to manage data and CI pipelines at scale, while giving developers self-serve access to Argo.
Try it at [pipekit.io/signup](https://pipekit.io/signup?utm_campaign=cherry-picker).
