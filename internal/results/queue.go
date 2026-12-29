package results

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// Lane is work that shares workers. Lanes with the same key, even in different
// runs, take turns; all others go side by side.
type Lane struct {
	Key     string         `json:"key"`
	Workers int            `json:"workers"`
	Waiting map[string]int `json:"waiting"` // Attempts not started yet, by label.
}

// Queue is what one run still has to play.
type Queue struct {
	PID   int     `json:"pid"`
	Lanes []*Lane `json:"lanes"`
}

// QueuePath is where a run keeps its queue.
func QueuePath(dir string, pid int) string {
	return filepath.Join(dir, ".queue", fmt.Sprintf("%d.json", pid))
}

// Alive reports whether a process exists.
func Alive(pid int) bool { return pid > 0 && syscall.Kill(pid, 0) == nil }

// Queues returns the queues of runs still going.
func Queues(dir string) []Queue {
	var all []Queue
	paths, _ := filepath.Glob(filepath.Join(dir, ".queue", "*.json"))
	for _, p := range paths {
		data, err := os.ReadFile(p)
		var q Queue
		if err != nil || json.Unmarshal(data, &q) != nil || !Alive(q.PID) {
			continue
		}
		all = append(all, q)
	}
	return all
}

// Left estimates the seconds until every queue is empty. secs is what an
// attempt usually takes, by label; running is how many are in progress, which
// are assumed to be half done.
func Left(queues []Queue, running map[string]int, secs func(label string) float64) float64 {
	lanes := map[string]float64{}
	n := 0
	for _, q := range queues {
		for _, l := range q.Lanes {
			key := l.Key
			if key == "" {
				key = fmt.Sprint("own ", n)
			}
			n++
			for label, w := range l.Waiting {
				lanes[key] += (float64(w) + float64(running[label])/2) * secs(label) / float64(max(1, l.Workers))
			}
		}
	}
	longest := 0.0
	for _, s := range lanes {
		longest = max(longest, s)
	}
	return longest
}
