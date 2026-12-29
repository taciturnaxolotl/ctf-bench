// Package provider builds Fantasy models with a spending cap, and tells a
// provider outage apart from a prompt the provider always rejects.
package provider

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"charm.land/fantasy/v2"
	"charm.land/fantasy/v2/adapters/hyper"
	"charm.land/fantasy/v2/api/chatcompletions"
	"charm.land/fantasy/v2/transport"
	"github.com/BurntSushi/toml"

	"github.com/taciturnaxolotl/ctf-bench/internal/results"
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
		URL    string `toml:"url"`
		Auth   string `toml:"auth"`
		KeyEnv string `toml:"key_env"`
		// Jobs is attempts at once across all its models. Without it, models
		// take turns, which a local server with one model loaded needs.
		Jobs int `toml:"jobs"`
	} `toml:"providers"`
	Models map[string]struct {
		Provider string         `toml:"provider"`
		ID       string         `toml:"id"`
		Cap      float64        `toml:"cap"`
		Effort   fantasy.Effort `toml:"effort"`
		Jobs     int            `toml:"jobs"`
		Context  int            `toml:"context"`
	} `toml:"models"`
}

// Load reads models.toml.
func Load(path string) (c Config, err error) {
	_, err = toml.DecodeFile(path, &c)
	return c, err
}

// Model is one entry of models.toml, shared by its attempts.
type Model struct {
	Label, ID, Provider string
	Effort              fantasy.Effort
	Jobs, Context       int
	url                 string
	auth                transport.Authorizer
	cap                 float64
	base                fantasy.Model
	mu                  sync.Mutex
	spent               float64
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
	auth := transport.Bearer(os.Getenv(p.KeyEnv))
	client := chatcompletions.New(p.URL, os.Getenv(p.KeyEnv))
	if p.Auth == "crush-hyper" { // The adapter adds /v1 itself.
		auth = &crushLogin{}
		client = &chatcompletions.Client{Transport: transport.Client{BaseURL: strings.TrimSuffix(p.URL, "/v1"), Auth: auth}, Adapter: hyper.Adapter()}
	}
	if m.Context == 0 {
		m.Context = 128000
	}
	return &Model{
		Label: label, ID: m.ID, Provider: m.Provider, Effort: m.Effort, Jobs: m.Jobs, Context: m.Context,
		url: p.URL, auth: auth, cap: m.Cap, base: client, spent: spent,
	}, nil
}

// Post sends a raw chat request with the provider's credentials.
func (m *Model) Post(ctx context.Context, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.url+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if m.auth != nil {
		if err := m.auth.Authorize(ctx, req, body); err != nil {
			return nil, err
		}
	}
	return http.DefaultClient.Do(req)
}

// Spend records a cost.
func (m *Model) Spend(usd float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.spent += usd
}

// OverCap reports ErrCap once the budget is gone. A zero cap means none.
func (m *Model) OverCap() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cap > 0 && m.spent >= m.cap {
		return fmt.Errorf("%w: $%.2f", ErrCap, m.cap)
	}
	return nil
}

// Session is the model as one attempt sees it.
type Session struct {
	fantasy.Model
	calls   []results.Call
	mu      sync.Mutex
	waited  time.Duration
	blocked bool
}

// Session starts an attempt. Waited time is kept apart so a slow provider
// does not look like a slow model.
func (m *Model) Session() *Session {
	s := &Session{}
	s.Model = fantasy.WithRetry(fantasy.RetryPolicy{
		Attempts:    10,
		IdleTimeout: fantasy.IdleTimeout{First: 30 * time.Minute, Between: 10 * time.Minute},
		OnRetry: func(ctx context.Context, r fantasy.Retry) *fantasy.Request {
			var e *fantasy.Error
			if errors.As(r.Err, &e) && e.Status == http.StatusServiceUnavailable && r.Attempt >= 4 && m.Alive(ctx) {
				s.mu.Lock()
				s.blocked = true
				s.mu.Unlock()
				return nil
			}
			if !r.Retryable && (!errors.Is(r.Err, fantasy.ErrAuth) || r.Attempt > 2) {
				return nil
			}
			s.mu.Lock()
			s.waited += r.Delay
			s.mu.Unlock()
			return r.Request
		},
	})(timed{m.base, s})
	return s
}

// timed logs every request, failed ones included. It sits inside the retry
// wrapper, so each try is one entry.
type timed struct {
	fantasy.Model
	s *Session
}

// Unwrap exposes the model for capability checks.
func (t timed) Unwrap() fantasy.Model { return t.Model }

func (t timed) Stream(ctx context.Context, req *fantasy.Request) iter.Seq2[fantasy.Event, error] {
	return func(yield func(fantasy.Event, error) bool) {
		start := time.Now()
		c := results.Call{At: start.UnixMilli(), Messages: len(req.Messages)}
		var u fantasy.Usage
		var routed string
		defer func() {
			c.MS = time.Since(start).Milliseconds()
			c.Served = cmp.Or(routed, c.Served)
			c.Prompt, c.Cached, c.Output, c.Reasoning, c.USD = u.InputTokens, u.CacheReadTokens, u.OutputTokens, u.ReasoningTokens, u.CostUSD
			t.s.mu.Lock()
			t.s.calls = append(t.s.calls, c)
			t.s.mu.Unlock()
		}()
		for ev, err := range t.Model.Stream(ctx, req) {
			if c.FirstMS == 0 && ev.Delta != "" {
				c.FirstMS = max(1, time.Since(start).Milliseconds())
			}
			if ev.Usage != nil {
				u = *ev.Usage
			}
			if ev.Info != nil {
				if to := results.Routed(ev.Info.Header); to != "" {
					routed = to
				}
				if ev.Info.Model != "" {
					c.Served = ev.Info.Model
				}
			}
			if ev.Kind == fantasy.EventFinish {
				c.Finish = ev.Finish.String()
			}
			if err != nil {
				c.Error = err.Error()
			}
			if !yield(ev, err) {
				return
			}
		}
	}
}

// ToolTime adds time spent in a tool to the request that asked for it.
func (s *Session) ToolTime(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if n := len(s.calls); n > 0 {
		s.calls[n-1].ToolMS += d.Milliseconds()
	}
}

// Calls returns the request log.
func (s *Session) Calls() []results.Call {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.calls)
}

// Waited is the time spent backing off.
func (s *Session) Waited() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.waited
}

// Blocked reports whether the last failure was about the prompt.
func (s *Session) Blocked() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.blocked
}

// Alive checks that a harmless prompt works.
func (m *Model) Alive(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	_, err := fantasy.Generate(ctx, m.base, &fantasy.Request{Model: m.ID, MaxTokens: 200, Messages: []fantasy.Message{fantasy.User("Say ok.")}})
	return err == nil
}

// crushLogin borrows Crush's Hyper login. Crush owns the token, so it does
// the refresh and we read what it stored.
type crushLogin struct{ mu sync.Mutex }

func (l *crushLogin) Authorize(ctx context.Context, req *http.Request, _ []byte) error {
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
	home, err := os.UserHomeDir()
	if err != nil {
		return "", 0, err
	}
	data, err := os.ReadFile(filepath.Join(home, ".local/share/crush/crush.json"))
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
