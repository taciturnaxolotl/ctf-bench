// Package provider sends requests to a model with its credentials, and keeps
// it under a spending cap.
package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
		URL    string `toml:"url"`
		Auth   string `toml:"auth"`
		KeyEnv string `toml:"key_env"`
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
	} `toml:"models"`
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
	url                         string
	auth                        func(context.Context, *http.Request) error
	cap                         float64
	mu                          sync.Mutex
	spent                       float64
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
		if key := os.Getenv(p.KeyEnv); key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		return nil
	}
	if p.Auth == "crush-hyper" {
		auth = new(crushLogin).authorize
	}
	if m.Context == 0 {
		m.Context = 128000
	}
	return &Model{
		Label: label, ID: m.ID, Provider: m.Provider, Effort: m.Effort, Jobs: m.Jobs, Context: m.Context,
		url: p.URL, auth: auth, cap: m.Cap, spent: spent,
	}, nil
}

// Post sends a raw chat request with the provider's credentials.
func (m *Model) Post(ctx context.Context, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.url+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if err := m.auth(ctx, req); err != nil {
		return nil, err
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

// Alive checks that a harmless prompt works.
func (m *Model) Alive(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	body, err := json.Marshal(map[string]any{"model": m.ID, "max_tokens": 200, "messages": []any{map[string]string{"role": "user", "content": "Say ok."}}})
	if err != nil {
		return false
	}
	resp, err := m.Post(ctx, body)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode/100 == 2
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
