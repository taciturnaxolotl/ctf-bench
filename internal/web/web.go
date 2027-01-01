// Package web serves a page that follows runs as they happen.
package web

import (
	"cmp"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/taciturnaxolotl/ctf-bench/internal/probe"
	"github.com/taciturnaxolotl/ctf-bench/internal/progress"
	"github.com/taciturnaxolotl/ctf-bench/internal/results"
	"github.com/taciturnaxolotl/ctf-bench/internal/transcript"
)

//go:embed page.html
var files embed.FS

type server struct {
	dir   string
	store *results.Store

	mu      sync.Mutex
	past    *results.Times
	learned time.Time
}

// times is what past attempts took. Reading them all is slow, so it is kept
// for a minute.
func (s *server) times() *results.Times {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.past == nil || time.Since(s.learned) > time.Minute {
		s.past, s.learned = results.NewTimes(results.Past(s.dir)), time.Now()
	}
	return s.past
}

// Serve runs until ctx ends. Transcripts are never sent, only numbers and
// the command each live attempt is running.
func Serve(ctx context.Context, addr, dir string) error {
	st, err := results.Open(dir)
	if err != nil {
		return err
	}
	defer st.Close()
	s := &server{dir: dir, store: st}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api", s.api)
	mux.HandleFunc("GET /events", s.events)
	mux.HandleFunc("GET /attempt", s.attempt)
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) { http.ServeFileFS(w, r, files, "page.html") })
	mux.Handle("GET /fonts/", http.StripPrefix("/fonts/", http.FileServer(http.Dir("fonts")))) // Optional.
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	fmt.Printf("live page: http://%s\n", l.Addr())
	srv := &http.Server{Handler: local(mux), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	if err := srv.Serve(l); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// local stops other websites from reading the page through DNS rebinding:
// a request must name an IP address or localhost.
func local(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		if host != "localhost" && net.ParseIP(host) == nil {
			http.Error(w, "use localhost or an IP address", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *server) live() []results.Live {
	all := []results.Live{}
	paths, _ := filepath.Glob(filepath.Join(s.dir, ".live", "*.json"))
	for _, p := range paths {
		data, err := os.ReadFile(p)
		var l results.Live
		if err != nil || json.Unmarshal(data, &l) != nil || !results.Alive(l.PID) {
			continue
		}
		all = append(all, l)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Started < all[j].Started })
	return all
}

// spread is the 10th, 50th and 90th percentile.
type spread [3]float64

func spreadOf(xs []float64) spread {
	if len(xs) == 0 {
		return spread{}
	}
	slices.Sort(xs)
	at := func(q float64) float64 { return xs[int(q*float64(len(xs)-1)+0.5)] }
	return spread{at(0.1), at(0.5), at(0.9)}
}

// common returns the challenges of the suites that at least half of the models
// have finished. Counting challenges one by one would let in a suite's popular
// few, and mark everyone who skipped them as unfinished.
func common(groups map[string][]results.Attempt) map[string]bool {
	suites, played := map[string]map[string]bool{}, map[string]map[string]bool{}
	for label, as := range groups {
		for _, a := range as {
			if a.Status == results.Infra {
				continue
			}
			for m, k := range map[*map[string]map[string]bool]string{&suites: a.Suite, &played: label + " " + a.Suite} {
				if (*m)[k] == nil {
					(*m)[k] = map[string]bool{}
				}
				(*m)[k][a.Suite+"/"+a.Task] = true
			}
		}
	}
	shared := map[string]bool{}
	for suite, tasks := range suites {
		done := 0
		for label := range groups {
			if len(played[label+" "+suite]) == len(tasks) {
				done++
			}
		}
		if 2*done >= len(groups) {
			maps.Copy(shared, tasks)
		}
	}
	return shared
}

// played is one scored attempt.
type played struct {
	Task   string         `json:"task"`  // suite/task
	Label  string         `json:"label"` // Which of the model's labels played it.
	N      int            `json:"n"`
	Status results.Status `json:"status"`
	Why    string         `json:"why"`
	Output int64          `json:"output"`
	Secs   int            `json:"secs"`
	USD    float64        `json:"usd"`
}

type model struct {
	Label   string           `json:"label"`
	Score   results.Interval `json:"score"`
	Tasks   int              `json:"tasks"`
	Alone   *probe.Speed     `json:"alone,omitempty"` // Speed with nothing else running.
	Refusal map[string]int   `json:"refusal,omitempty"`
	Credit  *float64         `json:"credit,omitempty"` // Mean partial credit, once every attempt has it.
	Causes  map[string]int   `json:"causes,omitempty"` // Why attempts failed, by label.
	Setups  []string         `json:"setups"`           // Agent versions and efforts played with.
	Partial bool             `json:"partial"`          // Has not played every challenge others have.
	Played  []played         `json:"played"`
	Rerun   int              `json:"rerun"`
	Running int              `json:"running"`
	Output  int64            `json:"output"`
	Prompt  int64            `json:"prompt"`
	Cached  int64            `json:"cached"`
	USD     float64          `json:"usd"`
	Speed   spread           `json:"speed"` // Tokens per second.
	First   spread           `json:"first"` // Seconds to the first token.
	WriteMS int64            `json:"write_ms"`
	WaitMS  int64            `json:"wait_ms"`
	ToolMS  int64            `json:"tool_ms"`
	Cut     int              `json:"cut"`    // Replies that hit the length limit.
	Served  map[string]int   `json:"served"` // Requests by the model that answered.

	speeds, firsts []float64
}

func (m *model) add(calls []results.Call) {
	for _, c := range calls {
		m.Output, m.Prompt, m.Cached, m.USD = m.Output+c.Output, m.Prompt+c.Prompt, m.Cached+c.Cached, m.USD+c.USD
		m.ToolMS += c.ToolMS
		if c.Cut() {
			m.Cut++
		}
		if c.FirstMS == 0 || c.Finish == "" {
			continue
		}
		m.WaitMS, m.WriteMS = m.WaitMS+c.FirstMS, m.WriteMS+c.MS-c.FirstMS
		m.firsts = append(m.firsts, float64(c.FirstMS)/1000)
		if v := c.Speed(); v > 0 {
			m.speeds = append(m.speeds, v)
		}
		if c.Served != "" {
			m.Served[c.Served]++
		}
	}
}

// events pushes a fresh snapshot whenever a result or a live attempt changes.
func (s *server) events(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	flush := http.NewResponseController(w)
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	var last string
	quiet := time.Now()
	for {
		if now := s.fingerprint(); now != last {
			data, err := s.snapshot(r.URL.Query().Get("suite"))
			if err != nil {
				slog.Error("Failed to read results", "error", err)
				return
			}
			if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
				return
			}
			last, quiet = now, time.Now()
		} else if time.Since(quiet) > 15*time.Second {
			if _, err := io.WriteString(w, ": still here\n\n"); err != nil {
				return
			}
			quiet = time.Now()
		}
		if err := flush.Flush(); err != nil {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-tick.C:
		}
	}
}

// fingerprint changes when any result or live file does.
func (s *server) fingerprint() string {
	h := fnv.New64a()
	for _, glob := range []string{"*/*/*.json", "*/*.json", ".progress/*/*/*.json", ".live/*.json", ".queue/*.json"} {
		paths, _ := filepath.Glob(filepath.Join(s.dir, glob))
		for _, p := range paths {
			if info, err := os.Stat(p); err == nil {
				fmt.Fprint(h, p, info.ModTime().UnixNano())
			}
		}
	}
	return fmt.Sprint(h.Sum64(), len(s.live()))
}

func (s *server) api(w http.ResponseWriter, r *http.Request) {
	data, err := s.snapshot(r.URL.Query().Get("suite"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

// agent reads which program played from the versions saved with an attempt.
func agent(harness string) string {
	if strings.Contains(harness, "Claude Code") {
		return "claude"
	}
	return "crush"
}

// attempt is one result and its session. Names are checked against the index,
// so a request cannot reach other files.
func (s *server) attempt(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	all, err := s.store.All()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	i := slices.IndexFunc(all, func(a results.Attempt) bool {
		return a.Label == q.Get("model") && a.Suite+"/"+a.Task == q.Get("task") && strconv.Itoa(a.N) == q.Get("n")
	})
	if i < 0 {
		http.NotFound(w, r)
		return
	}
	a := all[i]
	steps, err := transcript.Read(strings.TrimSuffix(results.Path(s.dir, a.Label, a.Suite, a.Task, a.N), ".json"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	a.Agent, a.Effort = a.Setup()
	a.Calls = nil
	var grade *progress.Grade
	if g, ok := progress.Read(s.dir, a); ok && a.Status != results.Solved {
		grade = &g
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{"attempt": a, "steps": steps, "grade": grade})
}

// credit is the mean partial credit over challenges, and why attempts failed.
// It is nil until every attempt is graded, so it is never a mix.
func (s *server) credit(all []results.Attempt) (*float64, map[string]int) {
	sums, n, causes := map[string]float64{}, map[string]float64{}, map[string]int{}
	for _, a := range all {
		if a.Status == results.Infra {
			continue
		}
		v, ok := progress.Score(s.dir, a)
		if !ok {
			return nil, nil
		}
		k := a.Suite + "/" + a.Task
		sums[k] += v
		n[k]++
		if g, ok := progress.Read(s.dir, a); ok && a.Status == results.Failed {
			causes[g.Cause]++
		}
	}
	if len(n) == 0 {
		return nil, nil
	}
	total := 0.0
	for k := range n {
		total += sums[k] / n[k]
	}
	total /= float64(len(n))
	return &total, causes
}

// name gives every label the name its model goes by: the shortest label, which
// is the one without a harness in front.
func name(all []results.Attempt, live []results.Live) map[string]string {
	model, short := map[string]string{}, map[string]string{}
	see := func(label, id string) {
		id = cmp.Or(id, label)
		model[label] = id
		if old := short[id]; old == "" || len(label) < len(old) || len(label) == len(old) && label < old {
			short[id] = label
		}
	}
	for _, a := range all {
		see(a.Label, a.Model)
	}
	for _, l := range live {
		see(l.Label, l.Model)
	}
	names := map[string]string{}
	for label, id := range model {
		names[label] = short[id]
	}
	return names
}

// snapshot is everything the page shows. An empty suite means all of them.
func (s *server) snapshot(suite string) ([]byte, error) {
	if _, err := s.store.Sync(); err != nil {
		return nil, err
	}
	all, err := s.store.All()
	if err != nil {
		return nil, err
	}
	all, _ = results.Under(all, results.DefaultLimits)
	by, groups, suites, tasks := map[string]*model{}, map[string][]results.Attempt{}, map[string]bool{}, map[string]bool{}
	playing := s.live()
	names, labels, agents := name(all, playing), map[string][]string{}, map[string]string{}
	// A row is a model. Its labels, one for each harness, count together.
	get := func(label, harness string) *model {
		row := names[label]
		if by[row] == nil {
			by[row] = &model{Label: row, Played: []played{}, Served: map[string]int{}}
		}
		if !slices.Contains(labels[row], label) {
			labels[row] = append(labels[row], label)
		}
		if harness != "" {
			agents[label] = harness
		}
		return by[row]
	}
	type recent struct {
		Label, Suite, Task, Why string
		Status                  results.Status
		Turns, Secs, N          int
		Output                  int64
		USD                     float64
		At                      int64
	}
	done := []recent{}
	for _, a := range all {
		suites[a.Suite] = true
		if suite != "" && a.Suite != suite {
			continue
		}
		m := get(a.Label, agent(a.Harness))
		m.add(a.Calls)
		groups[m.Label] = append(groups[m.Label], a)
		version, effort := a.Setup()
		if effort != "" {
			version += ", " + effort + " effort"
		}
		if a.Status != results.Infra && !slices.Contains(m.Setups, version) {
			m.Setups = append(m.Setups, version)
		}
		secs := a.Secs - a.WaitSecs
		if a.Status == results.Infra {
			m.Rerun++
		} else {
			tasks[a.Suite+"/"+a.Task] = true
			m.Played = append(m.Played, played{a.Suite + "/" + a.Task, a.Label, a.N, a.Status, a.Why, a.Output, secs, a.USD})
		}
		done = append(done, recent{a.Label, a.Suite, a.Task, a.Why, a.Status, a.Turns, secs, a.N, a.Output, a.USD, a.At})
	}
	live := []results.Live{}
	for _, l := range playing {
		suites[l.Suite] = true
		if suite != "" && l.Suite != suite {
			continue
		}
		live = append(live, l)
		m := get(l.Label, "")
		m.Running++
		m.add(l.Calls)
	}
	// New suites start with only a few players. Until half of the models have
	// finished one, it would compare them on different things.
	shared := tasks
	if suite == "" {
		shared = common(groups)
	}
	models := []*model{}
	for label, m := range by {
		groups[label] = slices.DeleteFunc(groups[label], func(a results.Attempt) bool { return !shared[a.Suite+"/"+a.Task] })
		if rates := results.Rates(groups[label]); len(rates) > 0 {
			m.Tasks, m.Score = len(rates), results.Mean(rates)
		}
		m.Partial = m.Tasks < len(shared)
		m.Credit, m.Causes = s.credit(groups[label])
		for _, l := range labels[label] {
			if v, ok := probe.Load[probe.Speed](s.dir, l, "speed"); ok {
				m.Alone = &v
			}
			if v, ok := probe.Load[probe.Refusals](s.dir, l, "refusal"); ok {
				m.Refusal = v.Count()
			}
		}
		m.Speed, m.First = spreadOf(m.speeds), spreadOf(m.firsts)
		models = append(models, m)
	}
	// A model that has only played a few challenges must not top the table.
	slices.SortFunc(models, func(a, b *model) int {
		if a.Partial != b.Partial {
			if b.Partial {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(b.Score.Mean, a.Score.Mean), cmp.Compare(a.Label, b.Label))
	})
	sort.Slice(done, func(i, j int) bool { return done[i].At > done[j].At })
	// What is waiting, over every suite: a run does not split by suite.
	queues, waiting := results.Queues(s.dir), map[string]int{}
	known, played := map[results.Job]bool{}, map[results.Job]bool{}
	for _, a := range all {
		known[results.Job{Suite: a.Suite, Task: a.Task}] = true
		if a.Status != results.Infra {
			played[results.Job{Label: a.Label, Suite: a.Suite, Task: a.Task}] = true
		}
	}
	for _, l := range playing {
		played[results.Job{Label: l.Label, Suite: l.Suite, Task: l.Task}] = true
	}
	results.Fill(queues, slices.SortedFunc(maps.Keys(known), func(a, b results.Job) int {
		return cmp.Compare(a.Suite+a.Task, b.Suite+b.Task)
	}), played)
	for _, q := range queues {
		for _, l := range q.Lanes {
			for label, n := range l.Waiting {
				if n > 0 {
					waiting[label] += n
				}
			}
		}
	}
	left, lanes := 0.0, map[string]float64{}
	for key, secs := range s.times().Left(queues, playing, time.Now().UnixMilli()) {
		left = max(left, secs)
		if strings.HasPrefix(key, "own ") {
			lanes["cloud"] = max(lanes["cloud"], secs)
		} else {
			lanes["local"] = max(lanes["local"], secs)
		}
	}
	return json.Marshal(map[string]any{
		"waiting": waiting, "left": left, "lanes": lanes,
		"now": time.Now().UnixMilli(), "suite": suite, "suites": slices.Sorted(maps.Keys(suites)), "tasks": len(tasks), "shared": slices.Sorted(maps.Keys(shared)), "names": names, "agents": agents,
		"models": models, "live": live, "recent": done[:min(len(done), 15)],
	})
}
