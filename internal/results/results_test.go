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
	keep, dropped := Under([]Attempt{{Task: "a", Limits: Limits{1, 2, 3}}, {Task: "b", Limits: Limits{1, 2, 4}}}, Limits{1, 2, 3})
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
