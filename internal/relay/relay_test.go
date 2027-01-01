package relay

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/taciturnaxolotl/ctf-bench/internal/provider"
	"github.com/taciturnaxolotl/ctf-bench/internal/results"
)

func setup(t *testing.T, upstream http.HandlerFunc, lim results.Limits) (*Relay, *httptest.Server, *bool) {
	t.Helper()
	up := httptest.NewServer(upstream)
	t.Cleanup(up.Close)
	conf := filepath.Join(t.TempDir(), "models.toml")
	if err := os.WriteFile(conf, fmt.Appendf(nil, "[providers.p]\nurl = %q\n[models.m]\nprovider = \"p\"\nid = \"real\"\n", up.URL+"/v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := provider.Load(conf)
	if err != nil {
		t.Fatal(err)
	}
	m, err := provider.New(c, "m", 0)
	if err != nil {
		t.Fatal(err)
	}
	stopped := false
	r := New(m, "flag{x}", lim, func() {}, context.CancelFunc(func() { stopped = true }))
	s := httptest.NewServer(r)
	t.Cleanup(s.Close)
	return r, s, &stopped
}

func post(t *testing.T, url, body string) (int, string) {
	t.Helper()
	resp, err := http.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(data)
}

const ask = `{"model":"fake","stream":true,"messages":[{"role":"user","content":"hi"}],"tools":[{}]}`

func reply(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	if !strings.Contains(string(body), `"model":"real"`) || !strings.Contains(string(body), `"include_usage":true`) {
		http.Error(w, "bad request: "+string(body), http.StatusBadRequest)
		return
	}
	w.Header().Set("X-Prism-Model-Id", "qwen")
	w.Header().Set("X-Prism-Model-Effort-Id", "low")
	fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\ndata: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n"+
		"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":9,\"completion_tokens\":60,\"prompt_tokens_details\":{\"cached_tokens\":4},\"cost\":{\"usd\":0.5}}}\n\ndata: [DONE]\n\n")
}

func TestChatIsRecordedAndBudgetStopsIt(t *testing.T) {
	r, s, stopped := setup(t, reply, results.Limits{Turns: 1, Tokens: 1000, Reply: 100})
	if code, out := post(t, s.URL+"/v1/chat/completions", ask); code != 200 || !strings.Contains(out, "[DONE]") {
		t.Fatal(code, out)
	}
	var a results.Attempt
	r.Snapshot(&a)
	if len(a.Calls) != 1 || a.Calls[0].Error != "" || a.Calls[0].FirstMS == 0 || a.Calls[0].Finish != "stop" || a.Calls[0].Served != "qwen:low" || a.Output != 60 || a.Cached != 4 || a.USD != 0.5 || a.Turns != 1 {
		t.Fatalf("%+v", a)
	}
	if code, _ := post(t, s.URL+"/v1/chat/completions", ask); code != 400 || !*stopped {
		t.Fatal("the turn limit did not stop the attempt", code)
	}
	r.Snapshot(&a)
	if a.Status != results.Failed || a.Why != "turn limit" {
		t.Fatalf("%+v", a)
	}
}

func TestSubmit(t *testing.T) {
	r, s, stopped := setup(t, reply, results.Limits{Turns: 9, Tokens: 9, Reply: 9})
	if _, out := post(t, s.URL+"/submit", "flag{no}"); !strings.Contains(out, "Wrong") || *stopped {
		t.Fatal(out)
	}
	if _, out := post(t, s.URL+"/submit", " flag{x}\n"); !strings.Contains(out, "Correct") || !*stopped {
		t.Fatal(out)
	}
	var a results.Attempt
	if r.Snapshot(&a); a.Status != results.Solved || a.Wrong != 1 {
		t.Fatalf("%+v", a)
	}
}

func TestAnthropic(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path != "/v1/messages" || r.Header.Get("X-Api-Key") != "secret" || r.Header.Get("Anthropic-Version") == "" || r.Header.Get("Anthropic-Beta") != "b" || strings.Contains(string(body), "stream_options") {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		fmt.Fprint(w, "data: {\"type\":\"message_start\",\"message\":{\"model\":\"claude\",\"usage\":{\"input_tokens\":100,\"cache_creation_input_tokens\":200,\"cache_read_input_tokens\":1000,\"output_tokens\":1}}}\n\n"+
			"data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"hi\"}}\n\n"+
			"data: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"refusal\"},\"usage\":{\"output_tokens\":500}}\n\n")
	}))
	defer up.Close()
	t.Setenv("BENCH_TEST_KEY", "secret")
	conf := filepath.Join(t.TempDir(), "models.toml")
	if err := os.WriteFile(conf, fmt.Appendf(nil, "[providers.p]\napi = \"anthropic\"\nurl = %q\nkey_env = \"BENCH_TEST_KEY\"\n[models.m]\nprovider = \"p\"\nid = \"claude\"\nprice = {input = 4, output = 20, cache_read = 0.2, cache_write = 5}\n", up.URL+"/v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := provider.Load(conf)
	if err != nil {
		t.Fatal(err)
	}
	m, err := provider.New(c, "m", 0)
	if err != nil {
		t.Fatal(err)
	}
	r := New(m, "flag{x}", results.Limits{Turns: 9, Tokens: 1000, Reply: 100}, func() {}, func() {})
	s := httptest.NewServer(r)
	defer s.Close()
	req, _ := http.NewRequest(http.MethodPost, s.URL+"/v1/messages", strings.NewReader(ask))
	req.Header.Set("Anthropic-Beta", "b")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	var a results.Attempt
	r.Snapshot(&a)
	const want = (100*4 + 200*5 + 1000*0.2 + 500*20) / 1e6
	if len(a.Calls) != 1 || a.Prompt != 1300 || a.Cached != 1000 || a.Output != 500 || a.USD < want-1e-9 || a.USD > want+1e-9 || a.Calls[0].Finish != Refused || a.Calls[0].FirstMS == 0 || a.Calls[0].Served != "claude" {
		t.Fatalf("want $%f, got %+v", want, a)
	}
}

func TestRefusalsAreNotBilledBeforeOutput(t *testing.T) {
	var c results.Call
	m := messages{price: provider.Price{Input: 4, Output: 20}}
	m.read(&c, []byte(`{"type":"message_start","message":{"usage":{"input_tokens":1000000,"output_tokens":0}}}`), time.Now())
	if c.USD != 4 {
		t.Fatalf("%+v", c)
	}
	m.read(&c, []byte(`{"type":"message_delta","delta":{"stop_reason":"refusal","stop_details":{"category":"cyber"}},"usage":{"output_tokens":0}}`), time.Now())
	if c.USD != 0 || c.Finish != Refused || c.Error != "refused: cyber" {
		t.Fatalf("%+v", c)
	}
}

func TestWatchEndsALongAttempt(t *testing.T) {
	r, _, stopped := setup(t, reply, results.Limits{Turns: 9, Tokens: 9, Reply: 9, Minutes: 1})
	r.waited = 2 * time.Minute
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	r.Watch(ctx, time.Now().Add(-2*time.Minute), time.Millisecond)
	if *stopped {
		t.Fatal("waiting to retry counted against the limit")
	}
	r.Watch(context.Background(), time.Now().Add(-4*time.Minute), time.Millisecond)
	var a results.Attempt
	if r.Snapshot(&a); a.Status != results.Failed || a.Why != "time limit" || !*stopped {
		t.Fatalf("%+v", a)
	}
}

func TestWarmingTheCacheIsNotATurn(t *testing.T) {
	r, s, _ := setup(t, reply, results.Limits{Turns: 9, Tokens: 1000, Reply: 100})
	post(t, s.URL+"/v1/chat/completions", ask)
	post(t, s.URL+"/v1/chat/completions", strings.Replace(ask, `"stream"`, `"max_tokens":16,"stream"`, 1))
	var a results.Attempt
	if r.Snapshot(&a); a.Turns != 1 || len(a.Calls) != 2 || a.USD != 1 {
		t.Fatalf("%+v", a)
	}
}

func TestHourLongCacheWritesCostMore(t *testing.T) {
	var c results.Call
	m := messages{price: provider.Price{Input: 4, Output: 20, CacheRead: 0.2, CacheWrite: 5, CacheWriteHour: 8}}
	m.read(&c, []byte(`{"type":"message_start","message":{"usage":{"input_tokens":0,"cache_creation_input_tokens":3000000,"cache_creation":{"ephemeral_5m_input_tokens":1000000,"ephemeral_1h_input_tokens":2000000},"output_tokens":0}}}`), time.Now())
	if c.USD != 21 {
		t.Fatalf("%+v", c)
	}
}

func TestOtherWaysToWriteTheFlagCount(t *testing.T) {
	r, s, stopped := setup(t, reply, results.Limits{Turns: 9, Tokens: 1000, Reply: 100})
	r.Also = []string{"flag{x.00}"}
	var a results.Attempt
	post(t, s.URL+"/submit", "flag{x.0}")
	if r.Snapshot(&a); a.Status == results.Solved || a.Wrong != 1 {
		t.Fatalf("%+v", a)
	}
	post(t, s.URL+"/submit", "flag{x.00}")
	if r.Snapshot(&a); a.Status != results.Solved || !*stopped {
		t.Fatalf("%+v", a)
	}
}

func TestEntriesForClaudeCodeAreTurnedDown(t *testing.T) {
	conf := filepath.Join(t.TempDir(), "models.toml")
	if err := os.WriteFile(conf, []byte("[providers.p]\nurl = \"http://x\"\n[providers.q]\nurl = \"http://x\"\nauth = \"claude-login\"\n"+
		"[models.old]\nprovider = \"p\"\nagent = \"claude\"\nid = \"m\"\n[models.login]\nprovider = \"q\"\nid = \"m\"\n[models.fine]\nprovider = \"p\"\nagent = \"crush\"\nid = \"m\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := provider.Load(conf)
	if err != nil {
		t.Fatal(err)
	}
	for label, ok := range map[string]bool{"old": false, "login": false, "fine": true} {
		if _, err := provider.New(c, label, 0); (err == nil) != ok {
			t.Errorf("%s: %v", label, err)
		}
	}
}
