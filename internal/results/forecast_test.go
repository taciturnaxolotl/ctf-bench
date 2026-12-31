package results

import (
	"math"
	"testing"
)

func took(label, task string, secs int) Attempt {
	return Attempt{Label: label, Suite: "s", Task: task, Status: Failed, Secs: secs}
}

func TestTimesUseTheBestEvidence(t *testing.T) {
	m := NewTimes([]Attempt{
		took("slow", "easy", 100), took("slow", "mid", 200), took("slow", "long", 600),
		took("fast", "easy", 10), took("fast", "mid", 20), took("fast", "other", 30),
	})
	hour := Limits{Minutes: 60}
	if got := m.Whole(Job{"slow", "s", "long"}, hour); got != 600 {
		t.Error("same model and challenge:", got)
	}
	// The long one took the slow model twice its mean, so twice the fast one's.
	if got := m.Whole(Job{"fast", "s", "long"}, hour); math.Abs(got-40) > 1e-9 {
		t.Error("scaled from another model:", got)
	}
	if got := m.Whole(Job{"new", "s", "mid"}, hour); got != 110 {
		t.Error("new model:", got)
	}
	if got := m.Whole(Job{"slow", "s", "long"}, Limits{Minutes: 5}); got != 300 {
		t.Error("over the limit:", got)
	}
	if got := m.Rest(Job{"slow", "s", "long"}, 450, hour); got != 150 {
		t.Error("rest:", got)
	}
	if got := m.Rest(Job{"slow", "s", "long"}, 3000, hour); got != 300 {
		t.Error("longer than any before:", got)
	}
}

func TestLeftPlaysOutTheQueues(t *testing.T) {
	m := NewTimes([]Attempt{took("a", "x", 100), took("a", "y", 300), took("b", "x", 50)})
	ax, ay, bx := Job{"a", "s", "x"}, Job{"a", "s", "y"}, Job{"b", "s", "x"}
	q := []Queue{
		{PID: 1, Lanes: []*Lane{
			{Key: "gpu", Workers: 2, Waiting: map[string]int{"a": 2, "b": 1}, Jobs: []Job{ax, ay, bx}},
			{Workers: 1, Waiting: map[string]int{"b": 2}, Jobs: []Job{bx, bx}},
		}},
		{PID: 2, Lanes: []*Lane{{Key: "gpu", Workers: 1, Waiting: map[string]int{"a": 1}, Jobs: []Job{ax}}}},
	}
	// The first run: x and y side by side take 300, then b's server starts and
	// takes 50. The second run waits for the same machine.
	got := m.Left(q, nil, 0)
	if got["gpu"] != 300+50+100 || got["own 0 1"] != 100 {
		t.Fatalf("%v", got)
	}
	// An attempt in progress holds a worker for the time it has left.
	live := []Live{{PID: 1, Label: "a", Suite: "s", Task: "y", Started: 0, Limits: Limits{Minutes: 60}}}
	q = []Queue{{PID: 1, Lanes: []*Lane{{Workers: 1, Waiting: map[string]int{"a": 1}, Jobs: []Job{ax}}}}}
	if got := m.Left(q, live, 200_000); got["own 0 0"] != 100+100 {
		t.Fatalf("%v", got)
	}
}

func TestFillNamesWhatAnOlderRunHasLeft(t *testing.T) {
	q := []Queue{{Lanes: []*Lane{{Waiting: map[string]int{"a": 1, "b": 2}}}}}
	Fill(q, []Job{{"", "s", "x"}, {"", "s", "y"}}, map[Job]bool{{"a", "s", "x"}: true})
	js := q[0].Lanes[0].Jobs
	if len(js) != 3 || js[0] != (Job{"a", "s", "y"}) || js[1] != (Job{"b", "s", "x"}) {
		t.Fatalf("%v", js)
	}
}
