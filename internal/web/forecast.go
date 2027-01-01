package web

import (
	"cmp"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/taciturnaxolotl/ctf-bench/internal/results"
)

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

// forecast is what runs still have to play, and the seconds that should take.
type forecast struct {
	waiting map[string]int // Attempts by model.
	left    float64
	lanes   map[string]float64 // Seconds for "cloud" and "local".
}

// forecast covers every suite, as a run does not split by suite. ids has the
// model behind each label.
func (s *server) forecast(all []results.Attempt, playing []results.Live, ids map[string]string) forecast {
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
					waiting[cmp.Or(ids[label], label)] += n
				}
			}
		}
	}
	f := forecast{waiting: waiting, lanes: map[string]float64{}}
	for key, secs := range s.times().Left(queues, playing, time.Now().UnixMilli()) {
		f.left = max(f.left, secs)
		if strings.HasPrefix(key, "own ") {
			f.lanes["cloud"] = max(f.lanes["cloud"], secs)
		} else {
			f.lanes["local"] = max(f.lanes["local"], secs)
		}
	}
	return f
}
