package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fake is a Crush server whose agent goes through the given states, one per
// poll, and stays in the last one.
type fake struct {
	mu     sync.Mutex
	states []struct {
		busy         bool
		queued, jobs int
	}
	polls   int
	prompts []string
	inits   []string
	reply   string
	// helper is a subagent's session, busy for the given number of polls.
	helper     string
	helperBusy int
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := f.states[min(f.polls, len(f.states)-1)]
	var in map[string]any
	if r.Method == http.MethodPost {
		_ = json.NewDecoder(r.Body).Decode(&in)
	}
	say := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	switch p := strings.TrimPrefix(r.URL.Path, "/v1/workspaces"); {
	case p == "":
		say(map[string]string{"id": "w"})
	case p == "/w/agent/init":
		data, _ := json.Marshal(in)
		f.inits = append(f.inits, string(data))
	case p == "/w/sessions":
		say(map[string]string{"id": "s"})
	case p == "/w/events":
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		f.mu.Unlock()
		<-r.Context().Done()
		f.mu.Lock()
	case p == "/w/agent":
		f.prompts = append(f.prompts, in["prompt"].(string))
		w.WriteHeader(http.StatusAccepted)
	case strings.HasSuffix(p, "/jobs/running"):
		say(now.jobs)
	case strings.HasSuffix(p, "/prompts/queued"):
		say(now.queued)
	case p == "/w/agent/sessions/s":
		say(map[string]bool{"is_busy": now.busy})
		f.polls++
	case f.helper != "" && p == "/w/agent/sessions/"+f.helper:
		say(map[string]bool{"is_busy": f.polls < f.helperBusy})
	case p == "/w/sessions/s/messages":
		_, _ = w.Write([]byte(f.reply))
	default:
		http.NotFound(w, r)
	}
}

func start(t *testing.T, f *fake) *driver {
	t.Helper()
	s := httptest.NewServer(f)
	t.Cleanup(s.Close)
	addr := s.Listener.Addr().String()
	return &driver{calm: 20 * time.Millisecond, stuck: 80 * time.Millisecond, every: 5 * time.Millisecond, http: &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, "tcp", addr)
		},
	}}}
}

type state = struct {
	busy         bool
	queued, jobs int
}

const done = `[{"role":"user","parts":[]},{"role":"assistant","parts":[{"type":"text","data":{"text":"flag{x}"}},{"type":"finish","data":{"reason":"end_turn"}}]}]`

func TestWaitsForJobsToReportBack(t *testing.T) {
	// The agent ends its turn with a job running, and the report wakes it.
	f := &fake{reply: done, states: []state{{true, 0, 0}, {false, 0, 1}, {false, 0, 1}, {false, 1, 0}, {true, 0, 0}, {false, 0, 0}}}
	d, file := start(t, f), filepath.Join(t.TempDir(), "s")
	text, err := d.run(t.Context(), "/work", "/data", file, "go", false)
	if err != nil || text != "flag{x}" || f.polls < 6 {
		t.Fatalf("%q %v after %d polls", text, err, f.polls)
	}
	if len(f.inits) != 1 || f.inits[0] != `{"interactive":true}` {
		t.Fatalf("init %v", f.inits)
	}
	if _, err := d.run(t.Context(), "/work", "/data", file, "more", true); err != nil || len(f.inits) != 1 || strings.Join(f.prompts, ",") != "go,more" {
		t.Fatalf("continue: %v %v %v", err, f.inits, f.prompts)
	}
}

func TestWaitsForSubagents(t *testing.T) {
	// The first dispatch was turned down, so only the second has a session.
	reply := `[{"id":"m0","role":"assistant","parts":[{"type":"tool_call","data":{"id":"c0","name":"agent_dispatch"}}]},
		{"id":"m1","role":"assistant","parts":[{"type":"tool_call","data":{"id":"c1","name":"agent_dispatch"}}]},` + done[1:]
	f := &fake{reply: reply, helper: "m1$$c1", helperBusy: 40, states: []state{{}}}
	text, err := start(t, f).run(t.Context(), "/work", "/data", filepath.Join(t.TempDir(), "s"), "go", false)
	if err != nil || text != "flag{x}" || f.polls <= 40 {
		t.Fatalf("%q %v after %d polls", text, err, f.polls)
	}
}

func TestDoesNotWaitForeverOnAJob(t *testing.T) {
	f := &fake{reply: done, states: []state{{false, 0, 1}}}
	began := time.Now()
	if _, err := start(t, f).run(t.Context(), "/work", "/data", filepath.Join(t.TempDir(), "s"), "go", false); err != nil || time.Since(began) < 80*time.Millisecond {
		t.Fatal(err, time.Since(began))
	}
}

func TestReportsAFailedTurn(t *testing.T) {
	f := &fake{states: []state{{}}, reply: `[{"role":"assistant","parts":[{"type":"finish","data":{"reason":"error","message":"Bad","details":"key"}}]}]`}
	if _, err := start(t, f).run(t.Context(), "/work", "/data", filepath.Join(t.TempDir(), "s"), "go", false); err == nil || !strings.Contains(err.Error(), "Bad key") {
		t.Fatal(err)
	}
}
