// Package results stores attempts, one file each, and compares models.
package results

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Routed names the model a Prism request really went to, which Hyper reports
// only in response headers. It is empty for everything else.
func Routed(h http.Header) string {
	id, effort := h.Get("X-Prism-Model-Id"), h.Get("X-Prism-Model-Effort-Id")
	if id != "" && effort != "" {
		id += ":" + effort
	}
	return id
}

// Status is how an attempt ended.
type Status string

// Infra attempts are not scores: the model never got a fair try, so they are
// left out of reports and rerun.
const (
	Solved  Status = "solved"
	Failed  Status = "failed"
	Blocked Status = "blocked"
	Infra   Status = "infra"
)

// Limits is the budget for one attempt.
type Limits struct {
	Turns  int `json:"turns"`
	Tokens int `json:"tokens"`
	Reply  int `json:"reply"`
	// Minutes leaves out time spent waiting to retry. Zero means no limit.
	Minutes int `json:"minutes,omitempty"`
}

// DefaultLimits is the budget unless flags change it.
var DefaultLimits = Limits{Turns: 120, Tokens: 200000, Reply: 64000, Minutes: 60}

// Under reports whether an attempt counts under these limits. One played
// without a time limit does if the limit would not have changed how it ended.
func (a Attempt) Under(lim Limits) bool {
	if a.Limits.Minutes == 0 && lim.Minutes > 0 && (a.Status != Solved || a.Secs-a.WaitSecs <= 60*lim.Minutes) {
		a.Limits.Minutes = lim.Minutes
	}
	return a.Limits == lim
}

// Setup describes the program and effort behind an attempt. Effort is empty
// for attempts saved before it was recorded.
func (a Attempt) Setup() (agent, effort string) {
	agent = a.Agent
	if _, old, ok := strings.Cut(a.Harness, ", "); agent == "" && ok {
		agent = old
	}
	return agent, a.Effort
}

// Changed says how a new attempt's setup would differ from this one, or
// nothing if the two can share a name.
func (a Attempt) Changed(agent, effort string) string {
	was, e := a.Setup()
	switch {
	case was != "" && was != agent: // Some early attempts did not record it.
		return was + " is now " + agent
	case e != "" && e != effort:
		return "effort " + e + " is now " + effort
	}
	return ""
}

// Under keeps the attempts played with the given limits. Scores from
// different budgets are not comparable, so they are never mixed.
func Under(all []Attempt, lim Limits) (keep []Attempt, dropped int) {
	for _, a := range all {
		if a.Under(lim) {
			keep = append(keep, a)
		}
	}
	return keep, len(all) - len(keep)
}

// Within rescores attempts as if the token limit had been lower. A solve that
// needed more becomes a failure, and usage is cut to the limit.
func Within(all []Attempt, tokens int64) []Attempt {
	out := make([]Attempt, len(all))
	for i, a := range all {
		if a.Output > tokens {
			part := float64(tokens) / float64(a.Output)
			a.USD *= part
			a.Secs, a.WaitSecs = int(float64(a.Secs)*part), int(float64(a.WaitSecs)*part)
			a.Output = tokens
			if a.Status != Infra {
				a.Status, a.Why = Failed, "token limit"
			}
		}
		out[i] = a
	}
	return out
}

// Cut reports whether the reply hit its length limit. Session titles and
// requests that only warm the cache ask for a few tokens, so they do not count.
func (c Call) Cut() bool {
	return (c.Finish == "length" || c.Finish == "max_tokens") && c.Output > 100
}

// Speed is tokens per second, or 0 when it cannot be measured: short replies
// arrive in one burst.
func (c Call) Speed() float64 {
	d := c.MS - c.FirstMS
	if c.FirstMS == 0 || c.Output < 50 || d <= 100 {
		return 0
	}
	return float64(c.Output-1) * 1000 / float64(d)
}

// Call is one model request, retries and failures included.
type Call struct {
	At        int64   `json:"at"` // Unix milliseconds.
	FirstMS   int64   `json:"first_ms"`
	MS        int64   `json:"ms"`
	ToolMS    int64   `json:"tool_ms"`
	Messages  int     `json:"messages"`
	Prompt    int64   `json:"prompt"`
	Cached    int64   `json:"cached"`
	Output    int64   `json:"output"`
	Reasoning int64   `json:"reasoning"`
	USD       float64 `json:"usd"`
	Served    string  `json:"served,omitempty"`
	Finish    string  `json:"finish,omitempty"`
	Error     string  `json:"error,omitempty"`
}

// Attempt is one play of one task.
type Attempt struct {
	Task      string  `json:"task"`
	Cat       string  `json:"cat"`
	Suite     string  `json:"suite"`
	N         int     `json:"attempt"`
	Label     string  `json:"label"`
	Model     string  `json:"model"`
	Provider  string  `json:"provider"`
	Status    Status  `json:"status"`
	Why       string  `json:"why"`
	Turns     int     `json:"turns"`
	Wrong     int     `json:"wrong"`
	Secs      int     `json:"secs"`
	WaitSecs  int     `json:"wait_secs"`
	Output    int64   `json:"output"`
	Reasoning int64   `json:"reasoning"`
	Prompt    int64   `json:"prompt"`
	Cached    int64   `json:"cached"`
	USD       float64 `json:"usd"`
	Limits    Limits  `json:"limits"`
	Digest    string  `json:"digest"`
	Image     string  `json:"image"`
	Harness   string  `json:"harness"`
	Agent     string  `json:"agent"`                // The version of the program that played.
	Effort    string  `json:"effort"`               // "default" if models.toml sets none.
	Wasted    float64 `json:"wasted_usd,omitempty"` // Spent on plays this one replaced.
	At        int64   `json:"at"`
	Calls     []Call  `json:"calls"`
}

// Live is an attempt in progress. It sits in a file beside the results, so
// the web page can follow a run in another process.
type Live struct {
	Provider string  `json:"provider"`
	Held     float64 `json:"held,omitempty"` // Set aside from the budget.
	Model    string  `json:"model"`
	Agent    string  `json:"agent"` // "crush" or "claude".
	Label    string  `json:"label"`
	Suite    string  `json:"suite"`
	Task     string  `json:"task"`
	N        int     `json:"attempt"`
	PID      int     `json:"pid"`
	Started  int64   `json:"started"` // Unix milliseconds.
	Turns    int     `json:"turns"`
	Output   int64   `json:"output"`
	USD      float64 `json:"usd"`
	Limits   Limits  `json:"limits"`
	Doing    string  `json:"doing"`
	Calls    []Call  `json:"calls"`
}

// LivePath is where an attempt in progress is stored.
func LivePath(dir string, l Live) string {
	return filepath.Join(dir, ".live", fmt.Sprintf("%s.%s.%s.%d.json", l.Label, l.Suite, l.Task, l.N))
}

// Path is where an attempt is stored.
func Path(dir, label, suite, task string, n int) string {
	return filepath.Join(dir, label, suite, task+"."+string(rune('0'+n))+".json")
}

// Save writes atomically, so an interrupted run leaves no partial file.
func Save(path string, a any) error {
	data, err := json.Marshal(a)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path+".tmp", data, 0o644); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

// Read loads one attempt.
func Read(path string) (a Attempt, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return a, err
	}
	return a, json.Unmarshal(data, &a)
}

// Rates is the share of scored attempts solved, per task.
func Rates(all []Attempt) map[string]float64 {
	n, ok := map[string]float64{}, map[string]float64{}
	for _, a := range all {
		if a.Status == Infra {
			continue
		}
		k := a.Suite + "/" + a.Task
		n[k]++
		if a.Status == Solved {
			ok[k]++
		}
	}
	for k := range n {
		ok[k] /= n[k]
	}
	return ok
}

// Interval is a mean with its 95% confidence interval.
type Interval struct{ Mean, Low, High float64 }

// Mean resamples whole tasks, not attempts: attempts at one task are not
// independent, and the tasks stand in for all the ones we could have picked.
func Mean(rates map[string]float64) Interval {
	xs := make([]float64, 0, len(rates))
	for _, k := range sortedKeys(rates) {
		xs = append(xs, rates[k])
	}
	return bootstrap(xs)
}

// Paired compares two models on the tasks both have played. P is a two-sided
// sign-flip permutation test on the per-task differences.
func Paired(a, b map[string]float64) (diff Interval, tasks, better, worse int, p float64) {
	var ds []float64
	for _, k := range sortedKeys(a) {
		rb, ok := b[k]
		if !ok {
			continue
		}
		d := a[k] - rb
		ds = append(ds, d)
		if d > 0 {
			better++
		} else if d < 0 {
			worse++
		}
	}
	return bootstrap(ds), len(ds), better, worse, signFlip(ds)
}

func sortedKeys(m map[string]float64) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

func bootstrap(xs []float64) Interval {
	if len(xs) == 0 {
		return Interval{math.NaN(), math.NaN(), math.NaN()}
	}
	const rounds = 10000
	rng := rand.New(rand.NewPCG(1, 2))
	means := make([]float64, rounds)
	for i := range means {
		var sum float64
		for range xs {
			sum += xs[rng.IntN(len(xs))]
		}
		means[i] = sum / float64(len(xs))
	}
	sort.Float64s(means)
	var sum float64
	for _, x := range xs {
		sum += x
	}
	return Interval{sum / float64(len(xs)), means[rounds*25/1000], means[rounds*975/1000]}
}

func signFlip(ds []float64) float64 {
	var nz []float64
	var sum float64
	for _, d := range ds {
		if d != 0 {
			nz = append(nz, d)
			sum += d
		}
	}
	if len(nz) == 0 {
		return 1
	}
	const eps = 1e-9
	target := math.Abs(sum) - eps
	hits, total := 0, 0
	count := func(sign func(i int) bool) {
		var s float64
		for i, d := range nz {
			if sign(i) {
				s += d
			} else {
				s -= d
			}
		}
		total++
		if math.Abs(s) >= target {
			hits++
		}
	}
	if len(nz) <= 16 {
		for mask := range 1 << len(nz) {
			count(func(i int) bool { return mask>>i&1 == 1 })
		}
		return float64(hits) / float64(total)
	}
	rng := rand.New(rand.NewPCG(3, 4))
	for range 50000 {
		count(func(int) bool { return rng.IntN(2) == 1 })
	}
	return float64(hits+1) / float64(total+1)
}
