// Package provider sends requests to a model with its credentials, and keeps
// it under a spending cap.
package provider

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/BurntSushi/toml"
)

var (
	// ErrBlocked means the provider rejects this prompt every time.
	ErrBlocked = errors.New("the provider rejects this prompt")
	// ErrCap means the model has used its budget.
	ErrCap = errors.New("spending cap reached")
)

// Config is models.toml.
type Config struct {
	Providers map[string]struct {
		// Budget is dollars for all of the provider's models together, over
		// every run. SpentBefore is what is not in the saved attempts.
		Budget      float64 `toml:"budget"`
		SpentBefore float64 `toml:"spent_before"`
		URL         string  `toml:"url"`
		// Auth is "crush-hyper" or "crush-claude", which borrow one of Crush's own
		// logins, or "claude-login" for a token from `claude setup-token`.
		Auth   string `toml:"auth"`
		KeyEnv string `toml:"key_env"`
		// API is "openai", the default, or "anthropic" for the Messages API.
		API string `toml:"api"`
		// Jobs is attempts at once across all its models. Without it, models
		// take turns, which a local server with one model loaded needs.
		Jobs int `toml:"jobs"`
	} `toml:"providers"`
	Models map[string]struct {
		Provider string  `toml:"provider"`
		ID       string  `toml:"id"`
		Cap      float64 `toml:"cap"`
		Effort   string  `toml:"effort"`
		Jobs     int     `toml:"jobs"`
		Context  int     `toml:"context"`
		// Agent is "crush", the default, or "claude" for the real Claude Code.
		Agent string `toml:"agent"`
		// Serve is a shell command that runs the model's server. With it, the
		// server is up only while the model plays.
		Serve string `toml:"serve"`
		// CacheWarming has Crush keep the prompt cache alive during long commands.
		CacheWarming bool `toml:"cache_warming"`
		// Vision says the model can look at images. Crush hides them otherwise.
		Vision bool `toml:"vision"`
		// Price is for providers that do not send a cost with each reply.
		Price Price `toml:"price"`
	} `toml:"models"`
}

// Price is in dollars per million tokens.
type Price struct {
	Input      float64 `toml:"input"`
	Output     float64 `toml:"output"`
	CacheRead  float64 `toml:"cache_read"`
	CacheWrite float64 `toml:"cache_write"`
	// CacheWriteHour is for entries kept an hour, which Claude Code asks for.
	// It is twice the input price if not set.
	CacheWriteHour float64 `toml:"cache_write_1h"`
}

// Load reads models.toml.
func Load(path string) (c Config, err error) {
	_, err = toml.DecodeFile(path, &c)
	return c, err
}

// Model is one entry of models.toml, shared by its attempts.
type Model struct {
	Label, ID, Provider, Effort string
	Jobs, Context               int
	Anthropic                   bool
	Claude                      bool // Played by Claude Code instead of Crush.
	Login                       bool // The key is a Claude Code login from `claude setup-token`.
	// Plan means Crush's own Claude login pays. The plan only serves requests
	// shaped like Claude Code, so none go out that an agent did not write.
	Plan                 bool
	Price                Price
	Serve                string
	CacheWarming, Vision bool
	url                  string
	auth                 func(context.Context, *http.Request) error
	client               *http.Client
	cap                  float64
	mu                   sync.Mutex
	spent, held, most    float64
	// Over reports whether the shared budget is gone.
	Over func() error
}

// New builds a model. spent is what earlier runs already cost.
func New(c Config, label string, spent float64) (*Model, error) {
	m, ok := c.Models[label]
	if !ok {
		return nil, fmt.Errorf("no model %q in models.toml", label)
	}
	p, ok := c.Providers[m.Provider]
	if !ok {
		return nil, fmt.Errorf("no provider %q in models.toml", m.Provider)
	}
	auth := func(_ context.Context, req *http.Request) error {
		if key := os.Getenv(p.KeyEnv); key != "" && p.API == "anthropic" && p.Auth != "claude-login" {
			req.Header.Set("X-Api-Key", key)
		} else if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		return nil
	}
	var client *http.Client
	if p.Auth == "crush-hyper" {
		auth = new(crushLogin).authorize
	}
	if p.Auth == "crush-claude" {
		if p.API != "anthropic" {
			return nil, fmt.Errorf("%s: a Claude subscription needs a provider with api = \"anthropic\"", label)
		}
		auth = new(claudeLogin).authorize
		client = http1Client
	}
	switch p.API {
	case "", "openai":
	case "anthropic":
		if m.Cap > 0 && (m.Price.Input == 0 || m.Price.Output == 0) {
			return nil, fmt.Errorf("%s has a cap but no price, and this API does not send costs", label)
		}
	default:
		return nil, fmt.Errorf("provider %s: unknown api %q", m.Provider, p.API)
	}
	switch m.Agent {
	case "", "crush":
		if p.Auth == "claude-login" {
			return nil, fmt.Errorf("%s: a Claude login only works with agent = \"claude\"", label)
		}
	case "claude":
		if p.API != "anthropic" {
			return nil, fmt.Errorf("%s: Claude Code needs a provider with api = \"anthropic\"", label)
		}
	default:
		return nil, fmt.Errorf("%s: unknown agent %q", label, m.Agent)
	}
	if p.KeyEnv != "" && os.Getenv(p.KeyEnv) == "" {
		return nil, fmt.Errorf("%s needs %s to be set", label, p.KeyEnv)
	}
	if m.Price.CacheWriteHour == 0 {
		m.Price.CacheWriteHour = 2 * m.Price.Input
	}
	if m.Context == 0 {
		m.Context = 128000
	}
	return &Model{
		Label: label, ID: m.ID, Provider: m.Provider, Effort: m.Effort, Jobs: m.Jobs, Context: m.Context,
		url: p.URL, auth: auth, client: client, cap: m.Cap, spent: spent, Anthropic: p.API == "anthropic", Claude: m.Agent == "claude", Login: p.Auth == "claude-login", Plan: p.Auth == "crush-claude", Price: m.Price, Serve: m.Serve, CacheWarming: m.CacheWarming, Vision: m.Vision,
	}, nil
}

// Post sends a raw model request with the provider's credentials. from is the
// agent's own request: its headers and query go to Anthropic as they are, apart
// from the credential.
func (m *Model) Post(ctx context.Context, body []byte, from *http.Request) (*http.Response, error) {
	path := "/chat/completions"
	if m.Anthropic {
		path = "/messages"
		if from != nil && from.URL.RawQuery != "" {
			path += "?" + from.URL.RawQuery
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.url+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	if m.Anthropic {
		req.Header.Set("Anthropic-Version", "2023-06-01")
		if from != nil {
			maps.Copy(req.Header, from.Header)
		}
		for _, h := range []string{"Authorization", "X-Api-Key", "Accept-Encoding", "Connection", "Content-Length"} {
			req.Header.Del(h)
		}
	}
	req.Header.Set("Content-Type", "application/json")
	if err := m.auth(ctx, req); err != nil {
		return nil, err
	}
	return cmp.Or(m.client, http.DefaultClient).Do(req)
}

// URL is where the model's requests go.
func (m *Model) URL() string { return m.url }

// Agent is the program in bin/ that plays this model.
func (m *Model) Agent() string {
	if m.Claude {
		return "claude"
	}
	return "crush"
}

// EffortName is the effort as saved with results.
func (m *Model) EffortName() string { return cmp.Or(m.Effort, "default") }

// Spend records a cost.
func (m *Model) Spend(usd float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.spent += usd
}

// Expect tells the model what an attempt has cost before.
func (m *Model) Expect(usd float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.most = max(m.most, usd)
}

// Need is what the next attempt may cost. Before a paid model has played, it is
// a guess, so that several cannot start at once on nothing.
func (m *Model) Need() float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.most == 0 && m.cap > 0 {
		return 1
	}
	return m.most
}

// CannotStart reports whether the model's own cap has no room for an attempt.
func (m *Model) CannotStart() bool {
	t, err := m.Open()
	if err == nil {
		t.Close()
	}
	return err != nil
}

// Tab is one attempt's share of the budget.
type Tab struct {
	m           *Model
	held, spent float64
}

// Open sets aside what the dearest attempt so far cost, so that one is not
// started only to be cut off by the cap.
func (m *Model) Open() (*Tab, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if left := m.cap - m.spent - m.held; m.cap > 0 && (left <= 0 || left < m.most) {
		return nil, fmt.Errorf("%w: $%.2f of $%.2f is free and an attempt can cost $%.2f", ErrCap, max(0, left), m.cap, m.most)
	}
	m.held += m.most
	return &Tab{m: m, held: m.most}, nil
}

// Spend records a cost.
func (t *Tab) Spend(usd float64) {
	t.m.Spend(usd)
	t.m.mu.Lock()
	defer t.m.mu.Unlock()
	t.spent += usd
	use := min(t.held, usd)
	t.held -= use
	t.m.held -= use
}

// Close gives back what was not used.
func (t *Tab) Close() {
	t.m.Expect(t.spent)
	t.m.mu.Lock()
	defer t.m.mu.Unlock()
	t.m.held -= t.held
	t.held = 0
}

// OverCap reports ErrCap once the budget is gone. A zero cap means none.
func (m *Model) OverCap() error {
	if m.Over != nil {
		if err := m.Over(); err != nil {
			return fmt.Errorf("%w: %w", ErrCap, err)
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cap > 0 && m.spent >= m.cap {
		return fmt.Errorf("%w: $%.2f", ErrCap, m.cap)
	}
	return nil
}

// Alive checks that a harmless prompt works. The plan only serves Claude Code's
// own requests, so there its credential standing in for one.
func (m *Model) Alive(ctx context.Context) bool {
	if m.Plan {
		_, left, err := readClaude()
		return err == nil && left > 0
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	body, err := json.Marshal(map[string]any{"model": m.ID, "max_tokens": 200, "messages": []any{map[string]string{"role": "user", "content": "Say ok."}}})
	if err != nil {
		return false
	}
	resp, err := m.Post(ctx, body, nil)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode/100 == 2
}

// http1Client is how Claude Code talks to Anthropic. Go would offer HTTP/2,
// which the real client never does.
var http1Client = func() *http.Client {
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	return &http.Client{Transport: &http.Transport{Protocols: protocols}}
}()

// crushFile is where Crush keeps the logins ctf-bench borrows.
func crushFile() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local/share/crush/crush.json"), nil
}

type claudeLogin struct{ mu sync.Mutex }

// authorize swaps in the access token of Crush's Claude login (`crush login
// claude`, with --long-lived for a year). It is read again for each request,
// since Crush keeps the credential fresh.
func (l *claudeLogin) authorize(ctx context.Context, req *http.Request) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	token, left, err := readClaude()
	if err != nil {
		return err
	}
	if left <= 0 {
		return errors.New("the Claude login in Crush has run out; run `crush login claude --force --long-lived`")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	return nil
}

// readClaude reads the Claude subscription token Crush stored, and how long
// it lasts.
func readClaude() (string, time.Duration, error) {
	path, err := crushFile()
	if err != nil {
		return "", 0, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", 0, err
	}
	var c struct {
		Providers map[string]struct {
			OAuth struct {
				AccessToken string `json:"access_token"`
				ExpiresAt   int64  `json:"expires_at"`
			} `json:"oauth"`
		} `json:"providers"`
	}
	if err := json.Unmarshal(data, &c); err != nil {
		return "", 0, err
	}
	p, ok := c.Providers["anthropic"]
	if !ok || p.OAuth.AccessToken == "" {
		return "", 0, errors.New("crush is not signed in to Claude")
	}
	return p.OAuth.AccessToken, time.Until(time.Unix(p.OAuth.ExpiresAt, 0)), nil
}

// crushLogin borrows Crush's Hyper login. Crush owns the token, so it does
// the refresh and we read what it stored.
type crushLogin struct{ mu sync.Mutex }

func (l *crushLogin) authorize(ctx context.Context, req *http.Request) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	token, left, err := readLogin()
	for _, model := range []string{"glm-5.3-flash", "mistral-5-nano", "qwen4-35b-a3b"} {
		if err != nil || left > time.Minute {
			break
		}
		cmd := exec.CommandContext(ctx, "crush", "run", "-q", "-m", "hyper/"+model, "Reply with ok.")
		cmd.Dir = os.TempDir()
		_ = cmd.Run()
		token, left, err = readLogin()
	}
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	return nil
}

func readLogin() (string, time.Duration, error) {
	path, err := crushFile()
	if err != nil {
		return "", 0, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", 0, err
	}
	var c struct {
		Providers struct {
			Hyper struct {
				OAuth struct {
					AccessToken string `json:"access_token"`
					ExpiresAt   int64  `json:"expires_at"`
				} `json:"oauth"`
			} `json:"hyper"`
		} `json:"providers"`
	}
	if err := json.Unmarshal(data, &c); err != nil {
		return "", 0, err
	}
	o := c.Providers.Hyper.OAuth
	if o.AccessToken == "" {
		return "", 0, errors.New("crush is not signed in to Hyper")
	}
	return o.AccessToken, time.Until(time.Unix(o.ExpiresAt, 0)), nil
}
