package relay

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/taciturnaxolotl/ctf-bench/internal/provider"
	"github.com/taciturnaxolotl/ctf-bench/internal/results"
)

// Ask sends one plain question, with no agent and no tools, and returns the
// answer without its reasoning.
func Ask(ctx context.Context, m *provider.Model, prompt string, limit int) (string, results.Call, error) {
	var c results.Call
	if m.Login || m.Plan {
		return "", c, errors.New("a Claude login is only for an agent, since the plan only serves requests shaped like Claude Code")
	}
	if err := m.OverCap(); err != nil {
		return "", c, err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	body := map[string]any{
		"model": m.ID, "stream": true, "max_tokens": limit,
		"messages": []any{map[string]string{"role": "user", "content": prompt}},
	}
	read := read
	if m.Anthropic {
		read = (&messages{price: m.Price}).read
	} else {
		body["stream_options"] = map[string]bool{"include_usage": true}
	}
	data, err := json.Marshal(body)
	if err != nil {
		return "", c, err
	}
	start := time.Now()
	c.At = start.UnixMilli()
	resp, err := m.Post(ctx, data, nil)
	if err != nil {
		return "", c, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 != 2 {
		text, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return "", c, fmt.Errorf("HTTP %d %s", resp.StatusCode, bytes.TrimSpace(text))
	}
	defer func() { m.Spend(c.USD) }()
	var text strings.Builder
	lines := bufio.NewReaderSize(resp.Body, 64<<10)
	for {
		line, err := lines.ReadBytes('\n')
		if data, ok := bytes.CutPrefix(line, []byte("data: ")); ok {
			read(&c, data, start)
			var v struct {
				Choices []struct {
					Delta struct {
						Content string `json:"content"`
					} `json:"delta"`
				} `json:"choices"`
				Delta struct {
					Text string `json:"text"`
				} `json:"delta"`
			}
			if json.Unmarshal(data, &v) == nil {
				text.WriteString(v.Delta.Text)
				for _, ch := range v.Choices {
					text.WriteString(ch.Delta.Content)
				}
			}
		}
		if err != nil {
			c.MS = time.Since(start).Milliseconds()
			if err != io.EOF {
				return text.String(), c, err
			}
			if c.Finish == "" {
				return text.String(), c, errors.New("the reply was cut off")
			}
			return text.String(), c, nil
		}
	}
}
