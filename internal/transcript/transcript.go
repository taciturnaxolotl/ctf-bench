// Package transcript reads the sessions Crush and Claude Code leave behind.
package transcript

import (
	"bufio"
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	_ "modernc.org/sqlite" // The driver.
)

// Step is one thing that happened in a session.
type Step struct {
	Kind string `json:"kind"` // prompt, thinking, text, tool, result, error or note.
	Name string `json:"name,omitempty"`
	Text string `json:"text"`
	Cut  int    `json:"cut,omitempty"` // Characters left out.
}

// longest is how much of one step is kept.
const longest = 20000

// Read is Full with very long steps cut short, for showing on a page.
func Read(base string) ([]Step, error) {
	steps, err := Full(base)
	for i, s := range steps {
		if r := []rune(s.Text); len(r) > longest {
			steps[i].Text, steps[i].Cut = string(r[:longest]), len(r)-longest
		}
	}
	return steps, err
}

// Full returns the session saved beside an attempt, whose path is given
// without its extension. It is empty if none was saved.
func Full(base string) ([]Step, error) {
	steps, err := crush(base + ".db")
	if errors.Is(err, fs.ErrNotExist) {
		steps, err = claude(base + ".jsonl")
	}
	if errors.Is(err, fs.ErrNotExist) {
		return []Step{}, nil
	}
	return steps, err
}

func crush(path string) ([]Step, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&immutable=1")
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	rows, err := db.Query("SELECT role, parts FROM messages ORDER BY created_at, rowid")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	steps := []Step{}
	for rows.Next() {
		var role, raw string
		if err := rows.Scan(&role, &raw); err != nil {
			return nil, err
		}
		var parts []struct {
			Type string `json:"type"`
			Data struct {
				Text     string `json:"text"`
				Thinking string `json:"thinking"`
				Name     string `json:"name"`
				Input    string `json:"input"`
				Content  string `json:"content"`
				IsError  bool   `json:"is_error"`
				Message  string `json:"message"`
				Details  string `json:"details"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(raw), &parts); err != nil {
			return nil, fmt.Errorf("read session: %w", err)
		}
		for _, p := range parts {
			d := p.Data
			switch p.Type {
			case "text":
				steps = add(steps, Step{Kind: speaker(role), Text: d.Text})
			case "reasoning":
				steps = add(steps, Step{Kind: "thinking", Text: d.Thinking})
			case "tool_call":
				steps = add(steps, Step{Kind: "tool", Name: d.Name, Text: input([]byte(d.Input))})
			case "tool_result":
				steps = add(steps, Step{Kind: result(d.IsError), Name: d.Name, Text: d.Content})
			case "finish":
				steps = add(steps, Step{Kind: "note", Text: strings.TrimSpace(d.Message + " " + d.Details)})
			}
		}
	}
	return steps, rows.Err()
}

func claude(path string) ([]Step, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	steps := []Step{}
	lines := bufio.NewReader(f)
	for {
		line, rerr := lines.ReadBytes('\n')
		var v struct {
			Type    string `json:"type"`
			Meta    bool   `json:"isMeta"`
			Message struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		// The file also logs requests and other records. Only the two kinds of
		// message matter, and the last line may be cut off.
		if json.Unmarshal(line, &v) == nil && !v.Meta && (v.Type == "user" || v.Type == "assistant") {
			var text string
			if json.Unmarshal(v.Message.Content, &text) == nil {
				steps = add(steps, Step{Kind: speaker(v.Message.Role), Text: text})
			}
			var parts []struct {
				Type     string          `json:"type"`
				Text     string          `json:"text"`
				Thinking string          `json:"thinking"`
				Name     string          `json:"name"`
				Input    json.RawMessage `json:"input"`
				Content  json.RawMessage `json:"content"`
				IsError  bool            `json:"is_error"`
			}
			_ = json.Unmarshal(v.Message.Content, &parts)
			for _, p := range parts {
				switch p.Type {
				case "text":
					steps = add(steps, Step{Kind: speaker(v.Message.Role), Text: p.Text})
				case "thinking":
					steps = add(steps, Step{Kind: "thinking", Text: p.Thinking})
				case "tool_use":
					steps = add(steps, Step{Kind: "tool", Name: p.Name, Text: input(p.Input)})
				case "tool_result":
					steps = add(steps, Step{Kind: result(p.IsError), Text: content(p.Content)})
				}
			}
		}
		if rerr == io.EOF {
			return steps, nil
		}
		if rerr != nil {
			return steps, rerr
		}
	}
}

func add(steps []Step, s Step) []Step {
	if s.Text = strings.TrimSpace(strings.ToValidUTF8(s.Text, "\uFFFD")); s.Text == "" && s.Kind != "tool" {
		return steps
	}
	return append(steps, s)
}

func speaker(role string) string {
	if role == "user" {
		return "prompt"
	}
	return "text"
}

func result(failed bool) string {
	if failed {
		return "error"
	}
	return "result"
}

// input shows a shell command as itself and anything else as JSON.
func input(raw []byte) string {
	var v map[string]any
	if json.Unmarshal(raw, &v) != nil {
		return string(raw)
	}
	if c, ok := v["command"].(string); ok {
		return c
	}
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	e.SetIndent("", "  ")
	_ = e.Encode(v)
	return strings.ReplaceAll(b.String(), `\n`, "\n")
}

// content is a string or a list of blocks.
func content(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var parts []struct {
		Text string `json:"text"`
	}
	_ = json.Unmarshal(raw, &parts)
	for _, p := range parts {
		text += p.Text + "\n"
	}
	return text
}
