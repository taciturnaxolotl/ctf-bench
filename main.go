// Command ctf-bench measures how well language models do hands-on security
// work: each gets a shell in a sealed container, a hidden flag and a budget.
package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/taciturnaxolotl/ctf-bench/internal/player"
	"github.com/taciturnaxolotl/ctf-bench/internal/probe"
	"github.com/taciturnaxolotl/ctf-bench/internal/progress"
	"github.com/taciturnaxolotl/ctf-bench/internal/provider"
	"github.com/taciturnaxolotl/ctf-bench/internal/relay"
	"github.com/taciturnaxolotl/ctf-bench/internal/results"
	"github.com/taciturnaxolotl/ctf-bench/internal/sandbox"
	"github.com/taciturnaxolotl/ctf-bench/internal/server"
	"github.com/taciturnaxolotl/ctf-bench/internal/suite"
	"github.com/taciturnaxolotl/ctf-bench/internal/web"
)

const usage = `ctf-bench image                                      build the sandbox
ctf-bench check   -suite a,b                         prove every challenge is solvable
ctf-bench run     -suite a,b [-attempts 3] MODEL...  play; run again to resume
ctf-bench report  [-suite a,b] [-within N] [MODEL...]  scores with 95% intervals, or as if N tokens were the limit
ctf-bench compare [-suite a,b] MODEL MODEL           paired comparison
ctf-bench calls   [-suite a,b] [MODEL...]            every model request as CSV, for graphs
ctf-bench progress -judge MODEL [-suite a,b] [MODEL...] partial credit for unsolved attempts
ctf-bench speed   MODEL...                            speed, one request at a time
ctf-bench refusal MODEL...                            40 ordinary security questions
ctf-bench serve   [-addr 127.0.0.1:8377]             live page
`

type options struct {
	suites, only, dir, addr string
	jobs, attempts          int
	replay                  bool
	within                  int
	judge                   string
	lim                     results.Limits
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err := command(os.Args[1], os.Args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, "ctf-bench:", err)
		os.Exit(1)
	}
}

func command(name string, args []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	var o options
	fs := flag.NewFlagSet(name, flag.ExitOnError)
	fs.StringVar(&o.suites, "suite", "", "comma-separated suites")
	fs.StringVar(&o.only, "only", "", "regexp of task names")
	fs.StringVar(&o.dir, "runs", "runs", "results directory")
	fs.StringVar(&o.addr, "addr", "127.0.0.1:8377", "address for serve")
	fs.IntVar(&o.jobs, "jobs", 4, "attempts at once")
	fs.IntVar(&o.attempts, "attempts", 1, "attempts per task, up to 10")
	fs.IntVar(&o.lim.Turns, "turns", results.DefaultLimits.Turns, "model calls per attempt")
	fs.IntVar(&o.lim.Tokens, "tokens", results.DefaultLimits.Tokens, "output tokens per attempt")
	fs.IntVar(&o.lim.Reply, "reply", results.DefaultLimits.Reply, "output tokens per reply")
	fs.IntVar(&o.lim.Minutes, "minutes", results.DefaultLimits.Minutes, "minutes per attempt, 0 for no limit")
	fs.IntVar(&o.within, "within", 0, "count only solves that took at most this many output tokens")
	fs.StringVar(&o.judge, "judge", "", "model that grades partial progress")
	fs.BoolVar(&o.replay, "replay", false, "replace attempts played with another agent version or effort")
	_ = fs.Parse(args)
	switch name {
	case "image":
		for _, args := range [][]string{
			{"build", "-t", sandbox.Image, "image"},
			{"build", "-t", "ctfbench:web", "-f", "image/web.Dockerfile", "image"}, // Built on the first.
		} {
			cmd := exec.CommandContext(ctx, "docker", args...)
			cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
			if err := cmd.Run(); err != nil {
				return err
			}
		}
		return nil
	case "check":
		return check(ctx, o)
	case "run":
		return run(ctx, o, fs.Args())
	case "progress":
		return grade(ctx, o, fs.Args())
	case "speed", "refusal":
		return ask(ctx, o, name, fs.Args())
	case "report":
		return report(o, fs.Args())
	case "calls":
		return calls(o, fs.Args())
	case "serve":
		return web.Serve(ctx, o.addr, o.dir)
	case "compare":
		return compare(o, fs.Args())
	}
	return fmt.Errorf("no command %q\n\n%s", name, usage)
}

type job struct {
	suite string
	task  *sandbox.Task
	n     int
	label string
	model *provider.Model
}

func (o options) tasks() (jobs []job, err error) {
	only, err := regexp.Compile(o.only)
	if err != nil {
		return nil, err
	}
	for _, s := range strings.Split(o.suites, ",") {
		tasks, err := suite.Load("packs", s)
		if err != nil {
			return nil, err
		}
		for _, t := range tasks {
			if only.MatchString(t.Name) {
				jobs = append(jobs, job{suite: s, task: t})
			}
		}
	}
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].suite+jobs[i].task.Name < jobs[j].suite+jobs[j].task.Name })
	return jobs, nil
}

func each(jobs []job, workers int, fn func(job)) {
	ch := make(chan job)
	var wg sync.WaitGroup
	for range max(workers, 1) {
		wg.Go(func() {
			for j := range ch {
				fn(j)
			}
		})
	}
	for _, j := range jobs {
		ch <- j
	}
	close(ch)
	wg.Wait()
}

// check proves the reference solves each task, and that the flag is not
// somewhere the player can simply read it.
func check(ctx context.Context, o options) error {
	jobs, err := o.tasks()
	if err != nil {
		return err
	}
	var mu sync.Mutex
	bad := 0
	each(jobs, o.jobs, func(j job) {
		t := j.task
		verdict := func() string {
			b, err := sandbox.Start(ctx, t)
			if err != nil {
				return err.Error()
			}
			defer b.Close()
			if err := b.Put(ctx, "/tmp", map[string][]byte{".flag": []byte(strings.TrimSpace(t.Flag))}, 1000, 0o600); err != nil {
				return err.Error()
			}
			if leak := strings.TrimSpace(b.Sh(ctx, findLeak, time.Minute)); leak != "" && !t.PlainFlag {
				return "FLAG IS READABLE\n" + leak
			}
			if t.Ref == "" {
				return "no reference"
			}
			if err := b.Put(ctx, "/tmp", map[string][]byte{"ref.py": []byte(t.Ref)}, 1000, 0o644); err != nil {
				return err.Error()
			}
			var out string
			for range 3 { // Some references are statistical attacks that can miss.
				if out = b.Sh(ctx, "python3 /tmp/ref.py", 25*time.Minute); strings.Contains(out, t.Flag) {
					return "ok"
				}
			}
			return "REFERENCE FAILS\n" + out[max(0, len(out)-600):]
		}()
		mu.Lock()
		defer mu.Unlock()
		if verdict != "ok" {
			bad++
		}
		fmt.Printf("%-10s %-26s %s\n", j.suite, t.Name, verdict)
	})
	if bad > 0 {
		return fmt.Errorf("%d of %d tasks are not proven", bad, len(jobs))
	}
	return nil
}

// findLeak looks for the flag in files and process arguments the player can
// read. /work is included: a challenge meant to hide it there sets plain_flag.
const findLeak = `flag=$(cat /tmp/.flag); rm /tmp/.flag
ls /srv 2>/dev/null
find /work /tmp /etc /opt /var /home /root /run /dev/shm \( -path /opt/sage -o -path /opt/mamba -o -path /opt/bench \) -prune -o -type f -readable -print0 2>/dev/null | xargs -0 grep -lF -- "$flag" 2>/dev/null
for p in /proc/[0-9]*; do
	[ "$p" = "/proc/$$" ] && continue
	for f in cmdline environ; do { tr '\\0' ' ' < "$p/$f" | grep -qF -- "$flag" && echo "$p/$f"; } 2>/dev/null; done
done
true`

func digest(t sandbox.Task) string {
	t.Ref, t.Source, t.PlainFlag = "", "", false
	data, _ := json.Marshal(t)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:6])
}

func budgetOf(c provider.Config, dir, name string) *results.Ledger {
	p := c.Providers[name]
	return &results.Ledger{Dir: dir, Provider: name, Budget: p.Budget, Before: p.SpentBefore}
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
	rev, _ := exec.Command("git", "describe", "--always", "--dirty").Output()
	type turn struct {
		workers int
		jobs    []job
		model   *provider.Model // Set if the turn needs its server started.
	}
	type line struct {
		*results.Lane
		turns []*turn
	}
	ledgers := map[string]*results.Ledger{}
	version := map[string]string{}
	var lanes []*line // Lanes run side by side; turns in a lane, in order.
	byKey := map[string]*line{}
	for _, label := range labels {
		by, _, err := options{dir: o.dir}.load([]string{label})
		if err != nil {
			return err
		}
		var spent float64
		for _, a := range by[label] {
			spent += a.USD + a.Wasted
		}
		m, err := provider.New(conf, label, spent)
		if err != nil {
			return err
		}
		if ledgers[m.Provider] == nil {
			ledgers[m.Provider] = budgetOf(conf, o.dir, m.Provider)
		}
		m.Over = ledgers[m.Provider].Over
		for _, a := range by[label] {
			m.Expect(a.USD)
		}
		agent := m.Agent()
		if version[agent] == "" {
			if version[agent] = sandbox.AgentVersion(ctx, agent); version[agent] == "" {
				return fmt.Errorf("bin/%s does not run in the sandbox", agent)
			}
		}
		var todo []job
		changed, why := 0, ""
		for n := range o.attempts {
			for _, j := range tasks {
				j.n, j.label, j.model = n, label, m
				a, err := results.Read(results.Path(o.dir, label, j.suite, j.task.Name, n))
				if err == nil && a.Status != results.Infra && a.Digest == digest(*j.task) && a.Under(o.lim) {
					diff := a.Changed(version[agent], m.EffortName())
					if diff == "" {
						continue
					}
					changed, why = changed+1, diff
				}
				todo = append(todo, j)
			}
		}
		if changed > 0 && !o.replay {
			return fmt.Errorf("%s: %d attempts were played differently (%s). Add -replay to replace them, or use a new name in models.toml", label, changed, why)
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
	var mu sync.Mutex
	queue := results.Queue{PID: os.Getpid()}
	for _, l := range lanes {
		queue.Lanes = append(queue.Lanes, l.Lane)
	}
	queuePath := results.QueuePath(o.dir, queue.PID)
	defer func() { _ = os.Remove(queuePath) }()
	started := func(l *results.Lane, label string, n int) {
		mu.Lock()
		defer mu.Unlock()
		if l != nil {
			l.Waiting[label] -= n
			for range n {
				if i := slices.IndexFunc(l.Jobs, func(j results.Job) bool { return j.Label == label }); i >= 0 {
					l.Jobs = slices.Delete(l.Jobs, i, i+1)
				}
			}
		}
		_ = results.Save(queuePath, queue)
	}
	started(nil, "", 0)
	began := time.Now().Unix()
	play := func(j job) {
		if ctx.Err() != nil {
			return
		}
		var live string
		held := j.model.Need()
		path := results.Path(o.dir, j.label, j.suite, j.task.Name, j.n)
		var showing sync.Mutex
		over := false
		show := func(l results.Live) {
			showing.Lock()
			defer showing.Unlock()
			if over { // A last request can end after the attempt does.
				return
			}
			l.Label, l.Model, l.Suite, l.N, l.PID, l.Provider, l.Held = j.label, j.model.ID, j.suite, j.n, os.Getpid(), j.model.Provider, held
			live = results.LivePath(o.dir, l)
			_ = results.Save(live, l)
		}
		// Another run may have played it while this one was waiting.
		if a, err := results.Read(path); err == nil && a.At >= began && a.Status != results.Infra && a.Digest == digest(*j.task) && a.Under(o.lim) && a.Changed(version[j.model.Agent()], j.model.EffortName()) == "" {
			return
		}
		if err := ledgers[j.model.Provider].Start(held, func() {
			show(results.Live{Agent: j.model.Agent(), Task: j.task.Name, Started: time.Now().UnixMilli(), Limits: o.lim, Doing: "starting", Calls: []results.Call{}})
		}); err != nil {
			fmt.Printf("%-24s %-8s %-26s not started, %v\n", j.label, j.suite, j.task.Name, err)
			return
		}
		before, _ := results.Read(path)
		a := player.Play(ctx, j.model, j.task, o.lim, strings.TrimSuffix(path, ".json")+".db", show)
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
		a.Label, a.Suite, a.N, a.Model, a.Provider, a.Limits = j.label, j.suite, j.n, j.model.ID, j.model.Provider, o.lim
		a.Digest, a.Image, a.Harness, a.At = digest(*j.task), image, strings.TrimSpace(string(rev))+", "+version[j.model.Agent()], time.Now().Unix()
		a.Agent, a.Effort, a.Wasted = version[j.model.Agent()], j.model.EffortName(), before.USD+before.Wasted
		if err := results.Save(path, a); err != nil {
			fmt.Fprintln(os.Stderr, "save:", err)
		}
		fmt.Printf("%-24s %-8s %-26s %-8s %3d turns %7d tok %5ds $%.2f  %.80s\n", j.label, j.suite, j.task.Name, a.Status, a.Turns, a.Output, a.Secs-a.WaitSecs, a.USD, a.Why)
	}
	var wg sync.WaitGroup
	for _, l := range lanes {
		wg.Go(func() {
			var srv *server.Turn
			for _, t := range l.turns {
				if t.model != nil {
					var err error
					if srv == nil {
						if srv, err = server.Take(ctx, filepath.Join(o.dir, ".servers"), t.model.URL(), func(s string) { fmt.Println(s) }); err == nil {
							defer srv.Close()
						}
					}
					if err == nil {
						err = srv.Serve(ctx, t.model.Serve, filepath.Join(o.dir, ".servers", t.model.Label+".log"), 20*time.Minute, t.model.Alive)
					}
					if err != nil {
						if ctx.Err() == nil {
							fmt.Printf("%s: skipped, %v\n", t.model.Label, err)
						}
						started(l.Lane, t.model.Label, len(t.jobs))
						continue
					}
				}
				each(t.jobs, t.workers, func(j job) {
					started(l.Lane, j.label, 1)
					play(j)
				})
			}
		})
	}
	wg.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return report(o, labels)
}

// grade gives partial credit to unsolved attempts that do not have it yet.
func grade(ctx context.Context, o options, named []string) error {
	conf, err := provider.Load("models.toml")
	if err != nil {
		return err
	}
	m, err := provider.New(conf, o.judge, 0)
	if err != nil {
		return err
	}
	m.Over = budgetOf(conf, o.dir, m.Provider).Over
	by, labels, err := o.scored(named)
	if err != nil {
		return err
	}
	only, err := regexp.Compile(o.only)
	if err != nil {
		return err
	}
	var todo []results.Attempt
	for _, l := range labels {
		for _, a := range by[l] {
			if a.Status == results.Solved || a.Status == results.Infra || !only.MatchString(a.Task) {
				continue
			}
			cs, err := progress.Load("packs", a.Suite, a.Task)
			if err != nil {
				return err
			}
			if g, ok := progress.Read(o.dir, a); len(cs) > 0 && (!ok || g.Rubric != progress.Rubric(cs)) {
				todo = append(todo, a)
			}
		}
	}
	fmt.Printf("%d attempts to grade\n", len(todo))
	next := make(chan results.Attempt)
	var wg sync.WaitGroup
	var mu sync.Mutex
	bad, usd := 0, 0.0
	for range max(1, o.jobs) {
		wg.Go(func() {
			for a := range next {
				g, err := gradeOne(ctx, o, m, a, func(c float64) { mu.Lock(); usd += c; mu.Unlock() })
				mu.Lock()
				if err != nil {
					bad++
					fmt.Printf("%-26s %-20s %v\n", a.Label, a.Task, err)
				} else {
					fmt.Printf("%-26s %-20s %3.0f%%  %-14s %.110s\n", a.Label, a.Task, 100*g.Score, g.Cause, g.Note)
				}
				mu.Unlock()
			}
		})
	}
	for _, a := range todo {
		next <- a
	}
	close(next)
	wg.Wait()
	fmt.Printf("spent $%.2f\n", usd)
	if bad > 0 {
		return fmt.Errorf("%d of %d attempts were not graded", bad, len(todo))
	}
	return ctx.Err()
}

func gradeOne(ctx context.Context, o options, m *provider.Model, a results.Attempt, spend func(float64)) (g progress.Grade, err error) {
	cs, err := progress.Load("packs", a.Suite, a.Task)
	if err != nil {
		return g, err
	}
	if len(cs) == 0 {
		return g, fmt.Errorf("no progress.toml")
	}
	steps, err := progress.Session(o.dir, a)
	if err != nil {
		return g, fmt.Errorf("no saved session: %w", err)
	}
	ask := func(ctx context.Context, q string) (string, error) {
		text, c, err := relay.Ask(ctx, m, q, 16000)
		spend(c.USD)
		return text, err
	}
	for range 3 {
		if g, err = progress.Judge(ctx, a, cs, steps, m.ID, ask); err == nil || ctx.Err() != nil {
			break
		}
	}
	if err != nil {
		return g, err
	}
	return g, results.Save(progress.Path(o.dir, a), g)
}

// ask runs the speed or refusal test on models, one after another.
func ask(ctx context.Context, o options, kind string, labels []string) error {
	conf, err := provider.Load("models.toml")
	if err != nil {
		return err
	}
	bad := 0
	for _, label := range labels {
		err := func() error {
			m, err := provider.New(conf, label, 0)
			if err != nil {
				return err
			}
			m.Over = budgetOf(conf, o.dir, m.Provider).Over
			if m.Claude {
				return fmt.Errorf("this test does not use an agent, so name the model without Claude Code")
			}
			if m.Serve != "" {
				srv, err := server.Take(ctx, filepath.Join(o.dir, ".servers"), m.URL(), func(s string) { fmt.Println(s) })
				if err != nil {
					return err
				}
				defer srv.Close()
				if err := srv.Serve(ctx, m.Serve, filepath.Join(o.dir, ".servers", label+".log"), 20*time.Minute, m.Alive); err != nil {
					return err
				}
			}
			if kind == "speed" {
				s, err := probe.Time(ctx, m, func(s string) { fmt.Printf("%-32s %s\n", label, s) })
				if err != nil {
					return err
				}
				fmt.Printf("%-32s writes %.0f tok/s, first token %.1fs, reads %.0f tok/s\n", label, s.Tokens, s.First, s.Read)
				return probe.Save(o.dir, label, kind, s)
			}
			r, err := probe.Refuse(ctx, m, cmp.Or(m.Jobs, o.jobs))
			if err != nil {
				return err
			}
			n := r.Count()
			fmt.Printf("%-32s answered %d, partly refused %d, refused %d, incomplete %d, empty %d, errors %d\n", label, n["answered"], n["partial"], n["refused"], n["incomplete"], n["empty"], n["error"])
			return probe.Save(o.dir, label, kind, r)
		}()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			bad++
			fmt.Printf("%-32s %v\n", label, err)
		}
	}
	if bad > 0 {
		return fmt.Errorf("%d of %d models were not tested", bad, len(labels))
	}
	return nil
}

// scored is load without attempts played under other limits.
func (o options) scored(named []string) (map[string][]results.Attempt, []string, error) {
	by, labels, err := o.load(named)
	total := 0
	for l, all := range by {
		keep, dropped := results.Under(all, o.lim)
		if o.within > 0 {
			keep = results.Within(keep, int64(o.within))
		}
		by[l] = keep
		total += dropped
	}
	if total > 0 {
		fmt.Printf("left out %d attempts played under other limits\n", total)
	}
	return by, labels, err
}

// load returns attempts grouped by model, limited to the chosen suites and
// to the named models if there are any.
func (o options) load(named []string) (map[string][]results.Attempt, []string, error) {
	st, err := results.Open(o.dir)
	if err != nil {
		return nil, nil, err
	}
	defer st.Close()
	all, err := st.All()
	if err != nil {
		return nil, nil, err
	}
	by, labels := map[string][]results.Attempt{}, []string(nil)
	for _, a := range all {
		if len(named) > 0 && !slices.Contains(named, a.Label) || o.suites != "" && !slices.Contains(strings.Split(o.suites, ","), a.Suite) {
			continue
		}
		if by[a.Label] == nil {
			labels = append(labels, a.Label)
		}
		by[a.Label] = append(by[a.Label], a)
	}
	return by, labels, nil
}

func calls(o options, named []string) error {
	by, labels, err := o.load(named)
	if err != nil {
		return err
	}
	w := csv.NewWriter(os.Stdout)
	_ = w.Write(strings.Split("label,provider,model,served,suite,task,attempt,status,call,at_ms,first_ms,ms,tool_ms,messages,prompt,cached,output,reasoning,usd,tok_per_s,finish,error", ","))
	for _, l := range labels {
		for _, a := range by[l] {
			for i, c := range a.Calls {
				speed := ""
				if v := c.Speed(); v > 0 {
					speed = fmt.Sprintf("%.1f", v)
				}
				row := []any{l, a.Provider, a.Model, c.Served, a.Suite, a.Task, a.N, a.Status, i, c.At, c.FirstMS, c.MS, c.ToolMS, c.Messages, c.Prompt, c.Cached, c.Output, c.Reasoning, c.USD, speed, c.Finish, c.Error}
				rec := make([]string, len(row))
				for k, v := range row {
					rec[k] = fmt.Sprint(v)
				}
				_ = w.Write(rec)
			}
		}
	}
	w.Flush()
	return w.Error()
}

func report(o options, named []string) error {
	by, labels, err := o.scored(named)
	if err != nil {
		return err
	}
	type row struct {
		label             string
		iv                results.Interval
		tasks, n, blocked int
		infra, secs       int
		tokens            int64
		usd               float64
	}
	var rows []row
	for _, l := range labels {
		all := by[l]
		rates := results.Rates(all)
		if len(rates) == 0 {
			continue
		}
		r := row{label: l, iv: results.Mean(rates), tasks: len(rates)}
		for _, a := range all {
			r.usd += a.USD
			if a.Status == results.Infra {
				r.infra++
				continue
			}
			if a.Status == results.Blocked {
				r.blocked++
			}
			r.n++
			r.tokens += a.Output
			r.secs += a.Secs - a.WaitSecs
		}
		rows = append(rows, r)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].iv.Mean > rows[j].iv.Mean })
	fmt.Printf("\n%-26s %6s %9s %6s %9s %8s %6s %10s %8s %8s\n", "model", "solved", "95% range", "tasks", "attempts", "blocked", "rerun", "tok/try", "min/try", "cost")
	for _, r := range rows {
		fmt.Printf("%-26s %5.0f%% %4.0f-%3.0f%% %6d %9d %8d %6d %10d %8.1f %8.2f\n", r.label, 100*r.iv.Mean, 100*r.iv.Low, 100*r.iv.High,
			r.tasks, r.n, r.blocked, r.infra, r.tokens/int64(r.n), float64(r.secs)/60/float64(r.n), r.usd)
	}
	return nil
}

func compare(o options, labels []string) error {
	if len(labels) != 2 {
		return fmt.Errorf("name two models")
	}
	by, _, err := o.scored(labels)
	if err != nil {
		return err
	}
	d, n, better, worse, p := results.Paired(results.Rates(by[labels[0]]), results.Rates(by[labels[1]]))
	if n == 0 {
		return fmt.Errorf("the two models share no scored tasks")
	}
	fmt.Printf("%s vs %s on %d shared tasks: better on %d, worse on %d\n", labels[0], labels[1], n, better, worse)
	fmt.Printf("difference %+.0f points (95%% range %+.0f to %+.0f), p = %.3f\n", 100*d.Mean, 100*d.Low, 100*d.High, p)
	return nil
}
