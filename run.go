package main

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/taciturnaxolotl/ctf-bench/internal/player"
	"github.com/taciturnaxolotl/ctf-bench/internal/provider"
	"github.com/taciturnaxolotl/ctf-bench/internal/results"
	"github.com/taciturnaxolotl/ctf-bench/internal/sandbox"
	"github.com/taciturnaxolotl/ctf-bench/internal/server"
)

// turn is work one set of workers plays through.
type turn struct {
	workers int
	jobs    []job
	model   *provider.Model // Set if the turn needs its server started.
}

// line is a lane and its turns. Lanes run side by side; turns in one, in order.
type line struct {
	*results.Lane
	turns []*turn
}

// runner plays jobs and saves how they went.
type runner struct {
	o                   options
	version, image, rev string
	began               int64
	ledgers             map[string]*results.Ledger // By provider.
	queue               *queue
}

func run(ctx context.Context, o options, labels []string) error {
	if len(labels) == 0 || o.attempts < 1 || o.attempts > 10 {
		return fmt.Errorf("name at least one model, and 1 to 10 attempts")
	}
	conf, err := provider.Load("models.toml")
	if err != nil {
		return err
	}
	tasks, err := o.tasks()
	if err != nil {
		return err
	}
	image, err := sandbox.ImageID(ctx)
	if err != nil {
		return err
	}
	version, err := sandbox.CrushVersion(ctx)
	if err != nil {
		return err
	}
	lanes, ledgers, err := plan(o, conf, tasks, version, labels)
	if err != nil {
		return err
	}
	rev, _ := exec.Command("git", "describe", "--always", "--dirty").Output()
	r := &runner{o: o, version: version, image: image, rev: strings.TrimSpace(string(rev)), began: time.Now().Unix(), ledgers: ledgers, queue: newQueue(o.dir, lanes)}
	defer r.queue.close()
	var wg sync.WaitGroup
	for _, l := range lanes {
		wg.Go(func() { r.work(ctx, l) })
	}
	wg.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return report(o, labels)
}

// plan decides what is left to play, and which of it may run side by side.
func plan(o options, conf provider.Config, tasks []job, version string, labels []string) ([]*line, map[string]*results.Ledger, error) {
	ledgers := map[string]*results.Ledger{}
	var lanes []*line
	byKey := map[string]*line{}
	for _, label := range labels {
		by, _, err := options{dir: o.dir}.load([]string{label})
		if err != nil {
			return nil, nil, err
		}
		var spent float64
		for _, a := range by[label] {
			spent += a.USD + a.Wasted
		}
		m, err := provider.New(conf, label, spent)
		if err != nil {
			return nil, nil, err
		}
		if ledgers[m.Provider] == nil {
			ledgers[m.Provider] = budgetOf(conf, o.dir, m.Provider)
		}
		m.Over = ledgers[m.Provider].Over
		for _, a := range by[label] {
			m.Expect(a.USD)
		}
		var todo []job
		changed, why := 0, ""
		for n := range o.attempts {
			for _, j := range tasks {
				j.n, j.label, j.model = n, label, m
				a, err := results.Read(results.Path(o.dir, label, j.suite, j.task.Name, n))
				if err == nil && a.Status != results.Infra && a.Digest == digest(*j.task) && a.Under(o.lim) {
					diff := a.Changed(version, m.EffortName())
					if diff == "" {
						continue
					}
					changed, why = changed+1, diff
				}
				todo = append(todo, j)
			}
		}
		if changed > 0 && !o.replay {
			return nil, nil, fmt.Errorf("%s: %d attempts were played differently (%s). Add -replay to replace them, or use a new name in models.toml", label, changed, why)
		}
		fmt.Printf("%s: %d of %d attempts to play\n", label, len(todo), len(tasks)*o.attempts)
		if len(todo) == 0 {
			continue
		}
		// Attempts at one provider share a pool if it says how many it takes.
		// Otherwise each model is a turn of its own, and models whose server we
		// start take turns with everything else at that address.
		pool := conf.Providers[m.Provider].Jobs
		key, workers := "provider "+m.Provider, cmp.Or(m.Jobs, pool, o.jobs)
		if m.Serve != "" {
			key, pool = m.URL(), 0
		} else if pool > 0 {
			workers = pool
		}
		l := byKey[key]
		if l == nil {
			l = &line{Lane: &results.Lane{Workers: workers, Waiting: map[string]int{}}}
			if m.Serve != "" {
				l.Key = key
			}
			byKey[key] = l
			lanes = append(lanes, l)
		}
		l.Waiting[label] += len(todo)
		for _, j := range todo {
			l.Jobs = append(l.Jobs, results.Job{Label: label, Suite: j.suite, Task: j.task.Name})
		}
		if pool > 0 && len(l.turns) > 0 {
			l.turns[0].jobs = append(l.turns[0].jobs, todo...)
			continue
		}
		t := &turn{workers: workers, jobs: todo}
		if m.Serve != "" {
			t.model = m
		}
		l.turns = append(l.turns, t)
	}
	return lanes, ledgers, nil
}

// queue tells the live page what has not started yet.
type queue struct {
	mu   sync.Mutex
	path string
	left results.Queue
}

func newQueue(dir string, lanes []*line) *queue {
	q := &queue{left: results.Queue{PID: os.Getpid()}}
	q.path = results.QueuePath(dir, q.left.PID)
	for _, l := range lanes {
		q.left.Lanes = append(q.left.Lanes, l.Lane)
	}
	_ = results.Save(q.path, q.left)
	return q
}

func (q *queue) close() { _ = os.Remove(q.path) }

// start takes a label's next n attempts off the queue.
func (q *queue) start(l *results.Lane, label string, n int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	l.Waiting[label] -= n
	for range n {
		if i := slices.IndexFunc(l.Jobs, func(j results.Job) bool { return j.Label == label }); i >= 0 {
			l.Jobs = slices.Delete(l.Jobs, i, i+1)
		}
	}
	_ = results.Save(q.path, q.left)
}

// work plays a lane, starting the servers its turns need.
func (r *runner) work(ctx context.Context, l *line) {
	var srv *server.Turn
	for _, t := range l.turns {
		if t.model != nil {
			var err error
			if srv == nil {
				if srv, err = server.Take(ctx, filepath.Join(r.o.dir, ".servers"), t.model.URL(), func(s string) { fmt.Println(s) }); err == nil {
					defer srv.Close()
				}
			}
			if err == nil {
				err = srv.Serve(ctx, t.model.Serve, filepath.Join(r.o.dir, ".servers", t.model.Label+".log"), 20*time.Minute, t.model.Alive)
			}
			if err != nil {
				if ctx.Err() == nil {
					fmt.Printf("%s: skipped, %v\n", t.model.Label, err)
				}
				r.queue.start(l.Lane, t.model.Label, len(t.jobs))
				continue
			}
		}
		each(t.jobs, t.workers, func(j job) {
			r.queue.start(l.Lane, j.label, 1)
			r.play(ctx, j)
		})
	}
}

// play makes one attempt and saves it.
func (r *runner) play(ctx context.Context, j job) {
	if ctx.Err() != nil {
		return
	}
	var live string
	held := j.model.Need()
	path := results.Path(r.o.dir, j.label, j.suite, j.task.Name, j.n)
	var showing sync.Mutex
	over := false
	show := func(l results.Live) {
		showing.Lock()
		defer showing.Unlock()
		if over { // A last request can end after the attempt does.
			return
		}
		l.Label, l.Model, l.Suite, l.N, l.PID, l.Provider, l.Held = j.label, j.model.ID, j.suite, j.n, os.Getpid(), j.model.Provider, held
		live = results.LivePath(r.o.dir, l)
		_ = results.Save(live, l)
	}
	// Another run may have played it while this one was waiting.
	if a, err := results.Read(path); err == nil && a.At >= r.began && a.Status != results.Infra && a.Digest == digest(*j.task) && a.Under(r.o.lim) && a.Changed(r.version, j.model.EffortName()) == "" {
		return
	}
	if err := r.ledgers[j.model.Provider].Start(held, func() {
		show(results.Live{Task: j.task.Name, Started: time.Now().UnixMilli(), Limits: r.o.lim, Doing: "starting", Calls: []results.Call{}})
	}); err != nil {
		fmt.Printf("%-24s %-8s %-26s not started, %v\n", j.label, j.suite, j.task.Name, err)
		return
	}
	before, _ := results.Read(path)
	a := player.Play(ctx, j.model, j.task, r.o.lim, strings.TrimSuffix(path, ".json")+".db", show)
	showing.Lock()
	over = true
	_ = os.Remove(live)
	showing.Unlock()
	if a.Status == results.Infra && a.Turns == 0 && j.model.CannotStart() {
		fmt.Printf("%-24s %-8s %-26s not started, %s\n", j.label, j.suite, j.task.Name, a.Why)
		return
	}
	if ctx.Err() != nil {
		return
	}
	a.Label, a.Suite, a.N, a.Model, a.Provider, a.Limits = j.label, j.suite, j.n, j.model.ID, j.model.Provider, r.o.lim
	a.Digest, a.Image, a.Harness, a.At = digest(*j.task), r.image, r.rev+", "+r.version, time.Now().Unix()
	a.Agent, a.Effort, a.Wasted = r.version, j.model.EffortName(), before.USD+before.Wasted
	if err := results.Save(path, a); err != nil {
		fmt.Fprintln(os.Stderr, "save:", err)
	}
	fmt.Printf("%-24s %-8s %-26s %-8s %3d turns %7d tok %5ds $%.2f  %.80s\n", j.label, j.suite, j.task.Name, a.Status, a.Turns, a.Output, a.Secs-a.WaitSecs, a.USD, a.Why)
}
