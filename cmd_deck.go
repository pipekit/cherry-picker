package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/alan/cherry-picker/internal/deck"
	"github.com/alan/cherry-picker/internal/state"
	"github.com/spf13/cobra"
)

// addDeckFlags adds the Today deck connection flags, defaulting from
// CHERRY_PICKER_DECK_URL, CHERRY_PICKER_DECK_ISSUER and
// CHERRY_PICKER_DECK_CLIENT_ID.
func addDeckFlags(c *cobra.Command, cfg *deck.Config) {
	c.Flags().StringVar(&cfg.URL, "deck-url", os.Getenv("CHERRY_PICKER_DECK_URL"), "Today deck MCP endpoint; empty turns the deck off")
	c.Flags().StringVar(&cfg.Issuer, "deck-issuer", os.Getenv("CHERRY_PICKER_DECK_ISSUER"), "OIDC issuer of the deck's sign-in")
	c.Flags().StringVar(&cfg.ClientID, "deck-client-id", os.Getenv("CHERRY_PICKER_DECK_CLIENT_ID"), "this tool's OAuth client on the deck")
}

func newDeckCmd(configFile *string) *cobra.Command {
	var cfg deck.Config
	deckCmd := &cobra.Command{
		Use:   "deck",
		Short: "Offer cherry-picks and dependency PRs to a Today deck",
		Long: `The daemon offers what needs you to a Today deck as cards: merges, approvals,
rebases and CI re-runs as one-press actions, and failed picks as work. These
commands sign in to the deck and show what would be offered.`,
	}
	login := &cobra.Command{
		Use:          "login",
		Short:        "Sign in to the deck with a device code",
		SilenceUsage: true,
		RunE: func(c *cobra.Command, _ []string) error {
			err := deck.Login(c.Context(), cfg, func(uri, code string) {
				fmt.Printf("To let cherry-picker use your deck, open\n\n  %s\n\nand enter the code %s\n\nWaiting…\n", uri, code)
			})
			if err == nil {
				fmt.Println("Signed in.")
			}
			return err
		},
	}
	logout := &cobra.Command{
		Use:          "logout",
		Short:        "Forget the deck sign-in",
		SilenceUsage: true,
		RunE:         func(*cobra.Command, []string) error { return deck.Logout(cfg) },
	}
	offers := &cobra.Command{
		Use:          "offers",
		Short:        "Print the cards the daemon would offer, as JSON",
		SilenceUsage: true,
		RunE: func(*cobra.Command, []string) error {
			o, err := buildOffers(*configFile)
			if err != nil {
				return err
			}
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			return enc.Encode(map[string][]deck.Card{deck.CherryPickSource: o.CherryPicks, deck.DepsSource: o.Deps})
		},
	}
	for _, c := range []*cobra.Command{login, logout} {
		addDeckFlags(c, &cfg)
	}
	deckCmd.AddCommand(login, logout, offers)
	return deckCmd
}

func buildOffers(configFile string) (deck.Offers, error) {
	st, err := state.Load(configFile)
	if err != nil {
		return deck.Offers{}, fmt.Errorf("loading state: %w", err)
	}
	exe, err := os.Executable()
	if err != nil {
		return deck.Offers{}, fmt.Errorf("finding cherry-picker: %w", err)
	}
	abs, err := filepath.Abs(configFile)
	if err != nil {
		return deck.Offers{}, fmt.Errorf("config path: %w", err)
	}
	return deck.Build(st, exe, abs), nil
}

// failureTTL is how long a failed action's message stays on its card.
const failureTTL = time.Hour

type failure struct {
	at      time.Time
	message string
}

// deckLink is the daemon's connection to the deck. Errors are logged, not
// fatal: GitHub work carries on if the deck is away.
type deckLink struct {
	client     *deck.Client
	failures   map[string]failure
	configFile string
}

func newDeckLink(ctx context.Context, cfg deck.Config, configFile string) (*deckLink, error) {
	d := &deckLink{configFile: configFile, failures: map[string]failure{}}
	if !cfg.Enabled() {
		return d, nil
	}
	client, err := deck.NewClient(ctx, cfg)
	if err != nil {
		return nil, err
	}
	d.client = client
	slog.Info("offering to the deck", "url", cfg.URL)
	return d, nil
}

func (d *deckLink) enabled() bool { return d.client != nil }

// sync offers both sources' current cards. A failed action's message
// stands in for its card's status for a while, so the deck shows why.
func (d *deckLink) sync(ctx context.Context) {
	if !d.enabled() {
		return
	}
	o, err := buildOffers(d.configFile)
	if err != nil {
		slog.Error("deck: building offers", "error", err)
		return
	}
	for src, cards := range map[string][]deck.Card{deck.CherryPickSource: o.CherryPicks, deck.DepsSource: o.Deps} {
		for i, c := range cards {
			if f, ok := d.failures[c.ID]; ok && time.Since(f.at) < failureTTL {
				cards[i].Status = f.message
			}
		}
		res, err := d.client.Sync(ctx, src, cards)
		if err != nil {
			slog.Error("deck: sync failed", "source", src, "error", err)
			continue
		}
		slog.Info("deck: synced", "source", src, "offered", len(cards), "added", len(res.Added),
			"updated", len(res.Updated), "withdrawn", len(res.Withdrawn), "ignored", len(res.Ignored))
	}
}

// runClaims carries out the actions pressed on the deck, reporting whether
// it ran any.
func (d *deckLink) runClaims(ctx context.Context) bool {
	claims, err := d.client.Claim(ctx)
	if err != nil {
		slog.Error("deck: claiming actions", "error", err)
		return false
	}
	if len(claims) == 0 {
		return false
	}
	o, err := buildOffers(d.configFile)
	if err != nil {
		slog.Error("deck: building offers", "error", err)
		return false
	}
	exe, err := os.Executable()
	if err != nil {
		slog.Error("deck: finding cherry-picker", "error", err)
		return false
	}
	for _, cl := range claims {
		steps, ok := o.Command(cl.CardID, cl.Action)
		if !ok {
			d.failures[cl.CardID] = failure{at: time.Now(), message: cl.Action + " no longer applies"}
			slog.Warn("deck: action no longer applies", "card", cl.CardID, "action", cl.Action)
			continue
		}
		if err := d.runSteps(ctx, exe, cl, steps); err != nil {
			d.failures[cl.CardID] = failure{at: time.Now(), message: cl.Action + " failed: " + err.Error()}
			slog.Error("deck: action failed", "card", cl.CardID, "action", cl.Action, "error", err)
			continue
		}
		delete(d.failures, cl.CardID)
	}
	return true
}

// runSteps runs an action's steps in order, stopping at the first that
// fails: approve-and-merge never merges after a failed approval.
func (d *deckLink) runSteps(ctx context.Context, exe string, cl deck.Claim, steps deck.Steps) error {
	for _, args := range steps {
		slog.Info("deck: running action", "card", cl.CardID, "action", cl.Action, "args", args)
		if err := d.run(ctx, exe, args); err != nil {
			if len(steps) > 1 {
				return fmt.Errorf("%s: %w", args[0], err)
			}
			return err
		}
	}
	return nil
}

func (d *deckLink) run(ctx context.Context, exe string, args []string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	c := exec.CommandContext(ctx, exe, append([]string{"--config", d.configFile}, args...)...) //nolint:gosec // G204: cherry-picker running its own subcommand, from its own offers
	out, err := c.CombinedOutput()
	if err == nil {
		return nil
	}
	// The last line usually says why.
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if last := strings.TrimSpace(lines[len(lines)-1]); last != "" {
		if len(last) > 200 {
			last = last[:200] + "…"
		}
		return errors.New(last)
	}
	return fmt.Errorf("cherry-picker %s: %w", strings.Join(args, " "), err)
}
