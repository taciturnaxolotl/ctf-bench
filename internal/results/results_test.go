package results

import (
	"math"
	"testing"
)

func rates(solved, total int) map[string]float64 {
	m := map[string]float64{}
	for i := range total {
		m[string(rune('A'+i))] = 0
		if i < solved {
			m[string(rune('A'+i))] = 1
		}
	}
	return m
}

func TestPairedMatchesExactSignTest(t *testing.T) {
	for _, c := range []struct {
		a, b, better int
		p            float64
	}{{16, 10, 6, 2.0 / 64}, {13, 10, 3, 2.0 / 8}, {10, 10, 0, 1}} {
		d, n, better, worse, p := Paired(rates(c.a, 20), rates(c.b, 20))
		if n != 20 || better != c.better || worse != 0 || math.Abs(p-c.p) > 1e-9 {
			t.Errorf("%d vs %d: n=%d better=%d worse=%d p=%v, want p=%v", c.a, c.b, n, better, worse, p, c.p)
		}
		if want := float64(c.a-c.b) / 20; math.Abs(d.Mean-want) > 1e-9 || d.Low > d.Mean || d.High < d.Mean {
			t.Errorf("interval %+v, want mean %v", d, want)
		}
	}
}

func TestRatesSkipInfraAndCountBlockedAsUnsolved(t *testing.T) {
	r := Rates([]Attempt{{Task: "a", Status: Solved}, {Task: "a", Status: Failed}, {Task: "a", Status: Infra}, {Task: "b", Status: Blocked}, {Task: "c", Status: Infra}})
	if len(r) != 2 || r["/a"] != 0.5 || r["/b"] != 0 {
		t.Fatalf("got %v", r)
	}
}

func TestUnderSeparatesBudgets(t *testing.T) {
	keep, dropped := Under([]Attempt{{Task: "a", Limits: Limits{Turns: 1, Tokens: 2, Reply: 3}}, {Task: "b", Limits: Limits{Turns: 1, Tokens: 2, Reply: 4}}}, Limits{Turns: 1, Tokens: 2, Reply: 3})
	if len(keep) != 1 || keep[0].Task != "a" || dropped != 1 {
		t.Fatal(keep, dropped)
	}
}

func TestIntervalNarrowsWithMoreTasks(t *testing.T) {
	small, big := Mean(rates(5, 10)), Mean(rates(25, 50))
	if big.High-big.Low >= small.High-small.Low {
		t.Fatalf("small %+v big %+v", small, big)
	}
}

func TestUntimedAttemptsCountUnlessTheLimitWouldHaveEndedASolve(t *testing.T) {
	lim := Limits{Turns: 1, Tokens: 2, Reply: 3, Minutes: 60}
	untimed := Limits{Turns: 1, Tokens: 2, Reply: 3}
	for _, c := range []struct {
		a    Attempt
		want bool
	}{
		{Attempt{Status: Solved, Secs: 3500, Limits: untimed}, true},
		{Attempt{Status: Solved, Secs: 3700, Limits: untimed}, false},
		{Attempt{Status: Solved, Secs: 3700, WaitSecs: 200, Limits: untimed}, true},
		{Attempt{Status: Failed, Secs: 3700, Limits: untimed}, true},
		{Attempt{Status: Solved, Secs: 10, Limits: Limits{Turns: 1, Tokens: 2, Reply: 3, Minutes: 30}}, false},
	} {
		if got := c.a.Under(lim); got != c.want {
			t.Errorf("%+v: got %v", c.a, got)
		}
	}
}

func TestChanged(t *testing.T) {
	old := Attempt{Harness: "abc, 2.1 (Claude Code)"}
	if d := old.Changed("2.1 (Claude Code)", "high"); d != "" {
		t.Error("an unrecorded effort counted as a change:", d)
	}
	if d := (Attempt{Harness: "abc, "}).Changed("2.1", "high"); d != "" {
		t.Error("an unrecorded version counted as a change:", d)
	}
	if old.Changed("2.2 (Claude Code)", "high") == "" {
		t.Error("missed a new version")
	}
	if (Attempt{Agent: "x", Effort: "default"}).Changed("x", "high") == "" {
		t.Error("missed a new effort")
	}
}

func TestLeftAddsLanesThatShareAServerAndNotOthers(t *testing.T) {
	q := []Queue{
		{Lanes: []*Lane{{Key: "gpu", Workers: 2, Waiting: map[string]int{"a": 4}}, {Workers: 1, Waiting: map[string]int{"b": 3}}}},
		{Lanes: []*Lane{{Key: "gpu", Workers: 1, Waiting: map[string]int{"a": 1}}}},
	}
	if got := Left(q, map[string]int{"a": 2}, func(string) float64 { return 10 }); got != 25+20 {
		t.Fatal(got)
	}
}

func TestWithinDropsSolvesThatNeededMore(t *testing.T) {
	in := []Attempt{{Status: Solved, Output: 100, USD: 1}, {Status: Solved, Output: 400, USD: 4, Secs: 40}, {Status: Blocked, Output: 5}}
	got := Within(in, 100)
	if got[0].Status != Solved || got[0].USD != 1 || got[1].Status != Failed || got[1].USD != 1 || got[1].Secs != 10 || got[2].Status != Blocked {
		t.Fatalf("%+v", got)
	}
	if in[1].Status != Solved {
		t.Fatal("changed the saved attempts")
	}
}
