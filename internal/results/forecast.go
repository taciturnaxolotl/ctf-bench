package results

import (
	"maps"
	"path/filepath"
	"slices"
	"strconv"
)

// Job is one attempt waiting to start.
type Job struct {
	Label string `json:"label"`
	Suite string `json:"suite"`
	Task  string `json:"task"`
}

// Times predicts how long attempts take from how long past ones took.
type Times struct {
	exact        map[Job][]float64 // Same model, same challenge.
	label, task  map[string][]float64
	all          []float64
	taskOverMean map[string]float64
}

func taskKey(suite, task string) string { return suite + "/" + task }

func mean(xs []float64) float64 {
	sum := 0.0
	for _, x := range xs {
		sum += x
	}
	return sum / float64(max(1, len(xs)))
}

// NewTimes learns from attempts. Time spent waiting on rate limits counts, as
// it passes all the same.
func NewTimes(past []Attempt) *Times {
	t := &Times{exact: map[Job][]float64{}, label: map[string][]float64{}, task: map[string][]float64{}, taskOverMean: map[string]float64{}}
	for _, a := range past {
		if a.Status == Infra || a.Secs <= 0 {
			continue
		}
		s, k := float64(a.Secs), taskKey(a.Suite, a.Task)
		j := Job{a.Label, a.Suite, a.Task}
		t.exact[j] = append(t.exact[j], s)
		t.label[a.Label] = append(t.label[a.Label], s)
		t.task[k] = append(t.task[k], s)
		t.all = append(t.all, s)
	}
	// A challenge is long or short relative to what its players usually take,
	// so that one only slow models played does not look hard.
	rel := map[string][]float64{}
	for _, a := range past {
		if m := mean(t.label[a.Label]); a.Status != Infra && a.Secs > 0 && m > 0 {
			k := taskKey(a.Suite, a.Task)
			rel[k] = append(rel[k], float64(a.Secs)/m)
		}
	}
	for k, r := range rel {
		t.taskOverMean[k] = mean(r)
	}
	return t
}

// likely returns times the attempt could take, best evidence first.
func (t *Times) likely(j Job) []float64 {
	if xs := t.exact[j]; len(xs) > 0 {
		return xs
	}
	own, k := t.label[j.Label], taskKey(j.Suite, j.Task)
	r, known := t.taskOverMean[k]
	switch {
	case len(own) >= 3 && known:
		return []float64{mean(own) * r}
	case len(t.task[k]) > 0:
		return t.task[k]
	case len(own) > 0:
		return own
	case len(t.all) > 0:
		return t.all
	}
	return []float64{600}
}

// Whole is the expected seconds of an attempt that has not started.
func (t *Times) Whole(j Job, lim Limits) float64 {
	s := mean(t.likely(j))
	if most := float64(lim.Minutes) * 60; most > 0 {
		s = min(s, most)
	}
	return s
}

// Rest is the expected seconds left of an attempt that has run for gone.
func (t *Times) Rest(j Job, gone float64, lim Limits) float64 {
	var over []float64
	for _, s := range slices.Concat(t.likely(j), t.task[taskKey(j.Suite, j.Task)]) {
		if s > gone {
			over = append(over, s-gone)
		}
	}
	most := float64(lim.Minutes)*60 - gone
	if len(over) == 0 { // Longer than any before it.
		return max(60, most/2)
	}
	if lim.Minutes > 0 {
		return max(0, min(mean(over), most))
	}
	return mean(over)
}

// Left plays out every queue and returns the seconds until each lane is empty,
// by what the lane shares. Lanes with one key take turns.
func (t *Times) Left(queues []Queue, live []Live, now int64) map[string]float64 {
	ends := map[string]float64{}
	taken := map[int]bool{}
	for qi, q := range queues {
		for li, l := range q.Lanes {
			key := l.Key
			if key == "" {
				key = "own " + strconv.Itoa(qi) + " " + strconv.Itoa(li)
			}
			free := make([]float64, max(1, l.Workers))
			i, lim := 0, Limits{Minutes: 60}
			for n, a := range live {
				if _, mine := l.Waiting[a.Label]; !mine || a.PID != q.PID || taken[n] {
					continue
				}
				taken[n], lim = true, a.Limits
				free[i%len(free)] += t.Rest(Job{a.Label, a.Suite, a.Task}, float64(now-a.Started)/1000, a.Limits)
				i++
			}
			// Models we serve ourselves are played one after another.
			last := ""
			for _, j := range l.Jobs {
				if l.Key != "" && last != j.Label && last != "" {
					all := slices.Max(free)
					for w := range free {
						free[w] = all
					}
				}
				last = j.Label
				w := slices.Index(free, slices.Min(free))
				free[w] += t.Whole(j, lim)
			}
			ends[key] += slices.Max(free)
		}
	}
	return ends
}

// Fill names the waiting attempts of runs that only recorded how many there
// are: the ones among tasks that are neither saved nor in progress.
func Fill(queues []Queue, tasks []Job, played map[Job]bool) {
	for _, q := range queues {
		for _, l := range q.Lanes {
			if len(l.Jobs) > 0 {
				continue
			}
			for _, label := range slices.Sorted(maps.Keys(l.Waiting)) {
				left := l.Waiting[label]
				for _, t := range tasks {
					if t.Label = label; left > 0 && !played[t] {
						l.Jobs = append(l.Jobs, t)
						left--
					}
				}
				for ; left > 0; left-- {
					l.Jobs = append(l.Jobs, Job{Label: label})
				}
			}
		}
	}
}

// Past reads the attempts in dir and in folders set aside next to it, such as
// runs-old for runs. An attempt that was copied counts once.
func Past(dir string) []Attempt {
	var all []Attempt
	type id struct {
		label, suite, task string
		n                  int
		at                 int64
	}
	seen := map[id]bool{}
	for _, glob := range []string{dir, dir + "-*"} {
		paths, _ := filepath.Glob(filepath.Join(glob, "*", "*", "*.json"))
		for _, p := range paths {
			a, err := Read(p)
			k := id{a.Label, a.Suite, a.Task, a.N, a.At}
			if err != nil || a.Label == "" || seen[k] {
				continue
			}
			seen[k] = true
			a.Calls = nil
			all = append(all, a)
		}
	}
	return all
}
