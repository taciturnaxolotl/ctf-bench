// Command crushdrive plays the part of Crush's interactive client inside a
// sandbox. It attaches to a running `crush server`, sends the prompt on stdin,
// and returns once the agent has nothing left to do. Unlike `crush run`, this
// lets finished background jobs report back and wake the agent.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// clientID names this client to the server. One client per sandbox.
const clientID = "6d0c2f0a-5f0b-4b57-9c53-1f3f0c1e7a10"

type driver struct {
	http *http.Client
	// calm is how long the agent must be idle to count as finished, as a
	// finished job takes a moment to become a new turn.
	calm time.Duration
	// stuck is how long to wait on jobs alone, such as a server that never
	// exits, before handing back.
	stuck time.Duration
	every time.Duration
}

// place is the conversation, kept for the next prompt.
type place struct {
	Workspace string `json:"workspace"`
	Session   string `json:"session"`
}

func (d *driver) call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://crush/v1"+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := d.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		return err
	}
	if res.StatusCode/100 != 2 {
		return fmt.Errorf("%s %s: HTTP %d %s", method, path, res.StatusCode, bytes.TrimSpace(data))
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(data, out)
}

// open starts an interactive agent and a session in dir.
func (d *driver) open(ctx context.Context, dir, data string) (p place, err error) {
	var ws, sess struct {
		ID string `json:"id"`
	}
	if err = d.call(ctx, "POST", "/workspaces", map[string]any{"path": dir, "data_dir": data, "permission_mode": "sysadmin", "client_id": clientID, "env": os.Environ()}, &ws); err != nil {
		return p, err
	}
	if err = d.call(ctx, "POST", "/workspaces/"+ws.ID+"/agent/init", map[string]any{"interactive": true}, nil); err != nil {
		return p, err
	}
	if err = d.call(ctx, "POST", "/workspaces/"+ws.ID+"/sessions", map[string]any{"title": "ctf"}, &sess); err != nil {
		return p, err
	}
	return place{ws.ID, sess.ID}, nil
}

// attach holds the event stream open, as the server ties a client to it.
func (d *driver) attach(ctx context.Context, p place) (<-chan struct{}, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://crush/v1/workspaces/"+p.Workspace+"/events?client_id="+clientID+"&session_id="+p.Session, nil)
	if err != nil {
		return nil, err
	}
	res, err := d.http.Do(req) //nolint:bodyclose // Closed when the stream ends.
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, fmt.Errorf("events: HTTP %d", res.StatusCode)
	}
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		defer res.Body.Close()
		_, _ = io.Copy(io.Discard, res.Body)
	}()
	return gone, nil
}

// helped reports whether a subagent still works for the session. An agent may
// end its turn to wait for one, as its report wakes it. Crush counts only shells
// as running jobs, so this looks at the session each dispatch opened.
func (d *driver) helped(ctx context.Context, p place) (bool, error) {
	var all []struct {
		ID    string `json:"id"`
		Parts []struct {
			Type string `json:"type"`
			Data struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"data"`
		} `json:"parts"`
	}
	if err := d.call(ctx, "GET", "/workspaces/"+p.Workspace+"/sessions/"+p.Session+"/messages", nil, &all); err != nil {
		return false, err
	}
	for _, m := range all {
		for _, part := range m.Parts {
			if part.Type != "tool_call" || !strings.HasPrefix(part.Data.Name, "agent") {
				continue
			}
			var s struct {
				Busy bool `json:"is_busy"`
			}
			// A dispatch that was turned down has no session, so an error is a no.
			err := d.call(ctx, "GET", "/workspaces/"+p.Workspace+"/agent/sessions/"+url.PathEscape(m.ID+"$$"+part.Data.ID), nil, &s)
			if err == nil && s.Busy {
				return true, nil
			}
		}
	}
	return false, ctx.Err()
}

// wait returns once the agent is idle with nothing queued or running.
func (d *driver) wait(ctx context.Context, p place) error {
	at := "/workspaces/" + p.Workspace + "/agent/sessions/" + p.Session
	var idle, alone time.Time
	for {
		var s struct {
			Busy bool `json:"is_busy"`
		}
		var queued, jobs int
		// Jobs come first: one that ends between two reads shows up as busy
		// or queued in the later ones.
		if err := errors.Join(d.call(ctx, "GET", at+"/jobs/running", nil, &jobs), d.call(ctx, "GET", at+"/prompts/queued", nil, &queued), d.call(ctx, "GET", at, nil, &s)); err != nil {
			return err
		}
		working := s.Busy || queued > 0
		if !working {
			var err error
			if working, err = d.helped(ctx, p); err != nil {
				return err
			}
		}
		now := time.Now()
		switch {
		case working:
			idle, alone = time.Time{}, time.Time{}
		case jobs > 0:
			idle = time.Time{}
			if alone.IsZero() {
				alone = now
			}
			if now.Sub(alone) >= d.stuck {
				return nil
			}
		default:
			alone = time.Time{}
			if idle.IsZero() {
				idle = now
			}
			if now.Sub(idle) >= d.calm {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(d.every):
		}
	}
}

// last returns the agent's final reply, and an error if it ended in one.
func (d *driver) last(ctx context.Context, p place) (string, error) {
	var all []struct {
		Role  string `json:"role"`
		Parts []struct {
			Type string `json:"type"`
			Data struct {
				Text    string `json:"text"`
				Reason  string `json:"reason"`
				Message string `json:"message"`
				Details string `json:"details"`
			} `json:"data"`
		} `json:"parts"`
	}
	if err := d.call(ctx, "GET", "/workspaces/"+p.Workspace+"/sessions/"+p.Session+"/messages", nil, &all); err != nil {
		return "", err
	}
	for i := len(all) - 1; i >= 0; i-- {
		if all[i].Role != "assistant" {
			continue
		}
		var text strings.Builder
		var failed error
		for _, part := range all[i].Parts {
			text.WriteString(part.Data.Text)
			if part.Type == "finish" && part.Data.Reason == "error" {
				failed = fmt.Errorf("%s %s", part.Data.Message, part.Data.Details)
			}
		}
		return text.String(), failed
	}
	return "", errors.New("the agent never replied")
}

func (d *driver) run(ctx context.Context, dir, data, state, prompt string, more bool) (string, error) {
	var p place
	var err error
	if more {
		var saved []byte
		if saved, err = os.ReadFile(state); err == nil {
			err = json.Unmarshal(saved, &p)
		}
	} else if p, err = d.open(ctx, dir, data); err == nil {
		saved, _ := json.Marshal(p)
		err = os.WriteFile(state, saved, 0o600)
	}
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	gone, err := d.attach(ctx, p)
	if err != nil {
		return "", err
	}
	go func() {
		<-gone
		cancel(errors.New("lost the connection to the Crush server"))
	}()
	if err := d.call(ctx, "POST", "/workspaces/"+p.Workspace+"/agent", map[string]any{"session_id": p.Session, "client_id": clientID, "prompt": prompt}, nil); err != nil {
		return "", err
	}
	if err := d.wait(ctx, p); err != nil {
		if cause := context.Cause(ctx); cause != nil {
			err = cause
		}
		return "", err
	}
	return d.last(ctx, p)
}

func main() {
	sock := flag.String("socket", "", "socket of the Crush server")
	dir := flag.String("dir", ".", "project directory")
	data := flag.String("data-dir", "", "Crush data directory")
	state := flag.String("state", "", "file that remembers the session")
	more := flag.Bool("continue", false, "continue the session")
	flag.Parse()
	prompt, err := io.ReadAll(os.Stdin)
	if err == nil {
		d := &driver{calm: 3 * time.Second, stuck: 10 * time.Minute, every: 500 * time.Millisecond, http: &http.Client{Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return new(net.Dialer).DialContext(ctx, "unix", *sock)
			},
		}}}
		var text string
		text, err = d.run(context.Background(), *dir, *data, *state, string(prompt), *more)
		fmt.Println(text)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
