// Package web serves a page that follows runs as they happen.
package web

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"syscall"
	"time"

	"github.com/taciturnaxolotl/ctf-bench/internal/results"
)

//go:embed page.html
var files embed.FS

type server struct {
	dir   string
	store *results.Store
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
		if err != nil || json.Unmarshal(data, &l) != nil || l.PID <= 0 || syscall.Kill(l.PID, 0) != nil {
			continue
		}
		all = append(all, l)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Started < all[j].Started })
	return all
}

type point struct {
	At    int64   `json:"at"`
	Speed float64 `json:"speed"`
	First int64   `json:"first"`
	Fresh int64   `json:"fresh"` // Prompt tokens that were not cached.
}

type model struct {
	Label    string             `json:"label"`
	Score    results.Interval   `json:"score"`
	Tasks    int                `json:"tasks"`
	Attempts int                `json:"attempts"`
	Solved   int                `json:"solved"`
	Blocked  int                `json:"blocked"`
	Rerun    int                `json:"rerun"`
	Running  int                `json:"running"`
	Output   int64              `json:"output"`
	Prompt   int64              `json:"prompt"`
	Cached   int64              `json:"cached"`
	USD      float64            `json:"usd"`
	Speed    float64            `json:"speed"`
	FirstMS  int64              `json:"first_ms"`
	WriteMS  int64              `json:"write_ms"`
	WaitMS   int64              `json:"wait_ms"`
	ToolMS   int64              `json:"tool_ms"`
	Points   []point            `json:"points"`
	Rates    map[string]float64 `json:"rates"` // Solve rate by suite/task.
}

func (m *model) add(calls []results.Call) {
	for _, c := range calls {
		m.Output, m.Prompt, m.Cached, m.USD = m.Output+c.Output, m.Prompt+c.Prompt, m.Cached+c.Cached, m.USD+c.USD
		m.ToolMS += c.ToolMS
		if c.FirstMS == 0 || c.Finish == "" {
			continue
		}
		d := c.MS - c.FirstMS
		m.WaitMS, m.WriteMS = m.WaitMS+c.FirstMS, m.WriteMS+d
		p := point{At: c.At, First: c.FirstMS, Fresh: max(0, c.Prompt-c.Cached), Speed: c.Speed()}
		m.Points = append(m.Points, p)
	}
}

func median[T int64 | float64](xs []T) T {
	if len(xs) == 0 {
		return 0
	}
	slices.Sort(xs)
	return xs[len(xs)/2]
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
			data, err := s.snapshot()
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
	for _, glob := range []string{"*/*/*.json", ".live/*.json"} {
		paths, _ := filepath.Glob(filepath.Join(s.dir, glob))
		for _, p := range paths {
			if info, err := os.Stat(p); err == nil {
				fmt.Fprint(h, p, info.ModTime().UnixNano())
			}
		}
	}
	return fmt.Sprint(h.Sum64(), len(s.live()))
}

func (s *server) api(w http.ResponseWriter, _ *http.Request) {
	data, err := s.snapshot()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

func (s *server) snapshot() ([]byte, error) {
	if _, err := s.store.Sync(); err != nil {
		return nil, err
	}
	all, err := s.store.All()
	if err != nil {
		return nil, err
	}
	all, _ = results.Under(all, results.DefaultLimits)
	live := s.live()
	by, groups := map[string]*model{}, map[string][]results.Attempt{}
	get := func(l string) *model {
		if by[l] == nil {
			by[l] = &model{Label: l, Points: []point{}}
		}
		return by[l]
	}
	type recent struct {
		Label, Suite, Task, Why string
		Status                  results.Status
		Turns, Secs             int
		Output                  int64
		USD                     float64
		At                      int64
	}
	done := []recent{}
	for _, a := range all {
		m := get(a.Label)
		m.add(a.Calls)
		groups[a.Label] = append(groups[a.Label], a)
		switch a.Status {
		case results.Infra:
			m.Rerun++
		case results.Solved:
			m.Solved++
			m.Attempts++
		case results.Blocked:
			m.Blocked++
			m.Attempts++
		default:
			m.Attempts++
		}
		done = append(done, recent{a.Label, a.Suite, a.Task, a.Why, a.Status, a.Turns, a.Secs - a.WaitSecs, a.Output, a.USD, a.At})
	}
	for _, l := range live {
		m := get(l.Label)
		m.Running++
		m.add(l.Calls)
	}
	models := []*model{}
	for label, m := range by {
		if rates := results.Rates(groups[label]); len(rates) > 0 {
			m.Tasks, m.Score, m.Rates = len(rates), results.Mean(rates), rates
		}
		var speeds []float64
		var firsts []int64
		for _, p := range m.Points {
			firsts = append(firsts, p.First)
			if p.Speed > 0 {
				speeds = append(speeds, p.Speed)
			}
		}
		m.Speed, m.FirstMS = median(speeds), median(firsts)
		sort.Slice(m.Points, func(i, j int) bool { return m.Points[i].At < m.Points[j].At })
		m.Points = m.Points[max(0, len(m.Points)-1500):]
		models = append(models, m)
	}
	sort.Slice(models, func(i, j int) bool {
		if models[i].Score.Mean != models[j].Score.Mean {
			return models[i].Score.Mean > models[j].Score.Mean
		}
		return models[i].Label < models[j].Label
	})
	sort.Slice(done, func(i, j int) bool { return done[i].At > done[j].At })
	return json.Marshal(map[string]any{"now": time.Now().UnixMilli(), "models": models, "live": live, "recent": done[:min(len(done), 25)]})
}
