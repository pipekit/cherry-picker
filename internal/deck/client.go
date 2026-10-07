package deck

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/zalando/go-keyring"
	"golang.org/x/oauth2"
)

// Config says where the deck is and how to sign in to it: an OAuth client
// that uses the device authorization grant.
type Config struct {
	// URL is the deck's MCP endpoint, e.g. https://deck.example/mcp.
	URL string
	// Issuer is the OIDC issuer the client belongs to.
	Issuer string
	// ClientID is this tool's own OAuth client, which the deck lets sync
	// only cherry-picker's sources.
	ClientID string
}

// Enabled reports whether a deck is configured.
func (c Config) Enabled() bool { return c.URL != "" }

func (c Config) validate() error {
	if c.URL == "" || c.Issuer == "" || c.ClientID == "" {
		return errors.New("deck: --deck-url, --deck-issuer and --deck-client-id are all needed")
	}
	return nil
}

// ErrNotLoggedIn means there's no saved sign-in: run `cherry-picker deck login`.
var ErrNotLoggedIn = errors.New("deck: not logged in: run `cherry-picker deck login`")

const keyringService = "cherry-picker-deck"

func (c Config) keyringUser() string { return c.Issuer + " " + c.ClientID }

func (c Config) oauth(ctx context.Context) (*oauth2.Config, error) {
	url := strings.TrimSuffix(c.Issuer, "/") + "/.well-known/openid-configuration"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("deck: discovery: %w", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("deck: discovery: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("deck: discovery: %s returned %s", url, resp.Status)
	}
	var d struct {
		Token  string `json:"token_endpoint"`
		Device string `json:"device_authorization_endpoint"`
	}
	if err = json.NewDecoder(resp.Body).Decode(&d); err != nil {
		return nil, fmt.Errorf("deck: discovery: %w", err)
	}
	if d.Device == "" {
		return nil, fmt.Errorf("deck: %s has no device authorization endpoint", c.Issuer)
	}
	return &oauth2.Config{
		ClientID: c.ClientID,
		Endpoint: oauth2.Endpoint{TokenURL: d.Token, DeviceAuthURL: d.Device, AuthStyle: oauth2.AuthStyleInParams},
		Scopes:   []string{"openid", "profile", "offline_access"},
	}, nil
}

// Login signs in with a device code: show says where to go and the code to
// type. The token is kept in the OS keyring.
func Login(ctx context.Context, c Config, show func(uri, code string)) error {
	if err := c.validate(); err != nil {
		return err
	}
	oc, err := c.oauth(ctx)
	if err != nil {
		return err
	}
	da, err := oc.DeviceAuth(ctx)
	if err != nil {
		return fmt.Errorf("deck: starting device login: %w", err)
	}
	show(da.VerificationURI, da.UserCode)
	tok, err := oc.DeviceAccessToken(ctx, da)
	if err != nil {
		return fmt.Errorf("deck: device login: %w", err)
	}
	return c.save(tok)
}

// Logout forgets the saved sign-in.
func Logout(c Config) error {
	if err := keyring.Delete(keyringService, c.keyringUser()); err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return fmt.Errorf("deck: keyring: %w", err)
	}
	return nil
}

func (c Config) save(tok *oauth2.Token) error {
	b, err := json.Marshal(tok) //nolint:gosec // G117: it's the token, going into the keyring
	if err != nil {
		return fmt.Errorf("deck: saving token: %w", err)
	}
	if err = keyring.Set(keyringService, c.keyringUser(), string(b)); err != nil {
		return fmt.Errorf("deck: keyring: %w", err)
	}
	return nil
}

func (c Config) load() (*oauth2.Token, error) {
	raw, err := keyring.Get(keyringService, c.keyringUser())
	if errors.Is(err, keyring.ErrNotFound) {
		return nil, ErrNotLoggedIn
	}
	if err != nil {
		return nil, fmt.Errorf("deck: keyring: %w", err)
	}
	var tok oauth2.Token
	if err = json.Unmarshal([]byte(raw), &tok); err != nil {
		return nil, fmt.Errorf("deck: saved token: %w", err)
	}
	return &tok, nil
}

// savingSource saves each new token, so a rotated refresh token survives
// restarts.
type savingSource struct {
	src  oauth2.TokenSource
	cfg  Config
	last string
	mu   sync.Mutex
}

// Token returns a valid token, refreshing and saving it as needed.
func (s *savingSource) Token() (*oauth2.Token, error) {
	tok, err := s.src.Token()
	if err != nil {
		return nil, fmt.Errorf("deck: refreshing sign-in (run `cherry-picker deck login` if it has expired): %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if tok.AccessToken != s.last {
		if err = s.cfg.save(tok); err != nil {
			return nil, err
		}
		s.last = tok.AccessToken
	}
	return tok, nil
}

// Client talks to the deck.
type Client struct {
	httpClient *http.Client
	cfg        Config
}

// NewClient returns a client using the saved sign-in.
func NewClient(ctx context.Context, c Config) (*Client, error) {
	if err := c.validate(); err != nil {
		return nil, err
	}
	tok, err := c.load()
	if err != nil {
		return nil, err
	}
	oc, err := c.oauth(ctx)
	if err != nil {
		return nil, err
	}
	// The token source outlives this call: the daemon refreshes for its
	// lifetime.
	long := context.WithoutCancel(ctx)
	src := &savingSource{src: oauth2.ReuseTokenSource(tok, oc.TokenSource(long, tok)), cfg: c, last: tok.AccessToken}
	hc := oauth2.NewClient(long, src)
	hc.Timeout = time.Minute
	return &Client{cfg: c, httpClient: hc}, nil
}

// call opens a session, calls one tool and decodes its result. The deck is
// stateless, so a session per call is cheap and survives deck restarts.
func (c *Client) call(ctx context.Context, tool string, args map[string]any, out any) error {
	t := &mcp.StreamableClientTransport{Endpoint: c.cfg.URL, HTTPClient: c.httpClient, DisableStandaloneSSE: true, MaxRetries: -1}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "cherry-picker", Version: "1"}, nil).Connect(ctx, t, nil)
	if err != nil {
		return fmt.Errorf("deck: connecting: %w", err)
	}
	defer func() { _ = cs.Close() }()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		return fmt.Errorf("deck: %s: %w", tool, err)
	}
	if res.IsError {
		var b strings.Builder
		for _, content := range res.Content {
			if tc, ok := content.(*mcp.TextContent); ok {
				b.WriteString(tc.Text)
			}
		}
		return fmt.Errorf("deck: %s refused: %s", tool, b.String())
	}
	if out == nil {
		return nil
	}
	b, err := json.Marshal(res.StructuredContent)
	if err != nil {
		return fmt.Errorf("deck: %s: %w", tool, err)
	}
	if err = json.Unmarshal(b, out); err != nil {
		return fmt.Errorf("deck: %s result: %w", tool, err)
	}
	return nil
}

// SyncResult is what the deck did with an offer.
type SyncResult struct {
	Added     []string `json:"added"`
	Updated   []string `json:"updated"`
	Withdrawn []string `json:"withdrawn"`
	Ignored   []string `json:"ignored"`
}

// Sync replaces a source's offer on the deck.
func (c *Client) Sync(ctx context.Context, source string, cards []Card) (SyncResult, error) {
	if cards == nil {
		cards = []Card{}
	}
	var out SyncResult
	err := c.call(ctx, "sync", map[string]any{"source": source, "cards": cards}, &out)
	return out, err
}

// Claim is an action pressed on one of this tool's cards.
type Claim struct {
	CardID string `json:"card_id"`
	Source string `json:"source"`
	Action string `json:"action"`
	Title  string `json:"title"`
}

// Claim takes the actions pressed on this tool's cards. Each is handed out
// once.
func (c *Client) Claim(ctx context.Context) ([]Claim, error) {
	var out struct {
		Claims []Claim `json:"claims"`
	}
	err := c.call(ctx, "claim_actions", map[string]any{"sources": []string{CherryPickSource, DepsSource}}, &out)
	return out.Claims, err
}
