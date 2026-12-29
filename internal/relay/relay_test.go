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
