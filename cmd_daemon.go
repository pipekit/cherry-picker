package main

import (
	"context"
	"fmt"
	"log/slog"
	"os/signal"
	"syscall"
	"time"

	"github.com/alan/cherry-picker/internal/commands"
	"github.com/alan/cherry-picker/internal/deck"
	"github.com/alan/cherry-picker/internal/github"
	"github.com/alan/cherry-picker/internal/refresh"
	"github.com/alan/cherry-picker/internal/state"
	"github.com/spf13/cobra"
)

func newDaemonCmd(configFile *string) *cobra.Command {
	var interval time.Duration
	var deckCfg deck.Config

	daemonCmd := &cobra.Command{
		Use:   "daemon",
		Short: "Run a background poller that keeps the state file fresh",
		Long: `Run an initial full scrape of both subsystems, then re-scrape on an
interval. After each tick the unified state file is updated atomically, so CLI
commands (status, merge, ...) always read fresh data without waiting on GitHub.
Runs in the foreground; stop with Ctrl-C.

Authenticates with the gh CLI login (run "gh auth login" first).

With --deck-url (or CHERRY_PICKER_DECK_URL) set, it also offers what needs you
to a Today deck as cards after every tick, and runs the actions pressed on them
(merge, approve, rebase, retry). Sign in first with "cherry-picker deck login".`,
		SilenceUsage: true,
		RunE: func(cobraCmd *cobra.Command, _ []string) error {
			return runDaemon(cobraCmd.Context(), *configFile, interval, deckCfg)
		},
	}

	daemonCmd.Flags().DurationVar(&interval, "interval", 5*time.Minute, "Polling interval between full scrapes")
	addDeckFlags(daemonCmd, &deckCfg)

	return daemonCmd
}

func runDaemon(parent context.Context, configFile string, interval time.Duration, deckCfg deck.Config) error {
	ctx, stop := signal.NotifyContext(parent, syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// Build the GitHub client once from the persisted org/repo.
	st, err := state.Load(configFile)
	if err != nil {
		return fmt.Errorf("failed to load config: %w (run 'config' or 'migrate' first)", err)
	}
	client, _, err := commands.InitializeGitHubClient(ctx, st.CherryView())
	if err != nil {
		return err
	}

	slog.Info("daemon starting", "config", configFile, "interval", interval.String())

	d, err := newDeckLink(ctx, deckCfg, configFile)
	if err != nil {
		return err
	}

	// Immediate full scrape, then on the interval.
	daemonTick(ctx, client, configFile)
	d.sync(ctx)

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	// Actions pressed on the deck are picked up much sooner than a tick.
	claims := time.NewTicker(30 * time.Second)
	defer claims.Stop()
	if !d.enabled() {
		claims.Stop()
	}

	for {
		select {
		case <-ctx.Done():
			slog.Info("daemon shutting down")
			return nil
		case <-ticker.C:
			daemonTick(ctx, client, configFile)
			d.sync(ctx)
		case <-claims.C:
			if d.runClaims(ctx) {
				// Show the outcome on the deck straight away.
				daemonTick(ctx, client, configFile)
				d.sync(ctx)
			}
		}
	}
}

// daemonTick runs one full scrape and commits it. Errors are logged and
// swallowed so the daemon keeps running; the next tick self-heals from GitHub.
func daemonTick(ctx context.Context, client *github.Client, configFile string) {
	start := time.Now()
	requestsBefore, notModifiedBefore := client.Requests(), client.NotModified()
	slog.Info("tick starting")

	snap, err := state.Load(configFile)
	if err != nil {
		slog.Error("tick: failed to load state", "error", err)
		return
	}

	refreshErr := refresh.All(ctx, client, snap)

	if err := state.Update(configFile, func(cur *state.Config) error {
		cur.MergeFetched(snap)
		return nil
	}); err != nil {
		slog.Error("tick: failed to save state", "error", err)
	}
	if refreshErr != nil {
		slog.Warn("tick: refresh had errors", "error", refreshErr)
	}

	slog.Info("tick complete", "duration", time.Since(start).String(),
		"github_requests", client.Requests()-requestsBefore,
		"not_modified", client.NotModified()-notModifiedBefore)
}
