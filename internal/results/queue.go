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
	Waiting map[string]int `json:"waiting"`        // Attempts not started yet, by label.
	Jobs    []Job          `json:"jobs,omitempty"` // The same ones, in the order they start.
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
