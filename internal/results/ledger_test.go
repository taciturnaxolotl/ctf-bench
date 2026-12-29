package results

import (
	"os"
	"sync"
	"testing"
)

func TestLedgerHoldsRoomAcrossRuns(t *testing.T) {
	dir := t.TempDir()
	if err := Save(Path(dir, "a", "s", "t", 0), Attempt{Provider: "p", USD: 3, Wasted: 1}); err != nil {
		t.Fatal(err)
	}
	if err := Save(Path(dir, "b", "s", "t", 0), Attempt{Provider: "other", USD: 99}); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	started := 0
	var wg sync.WaitGroup
	for i := range 6 { // Each has its own ledger, like a run in another terminal.
		wg.Go(func() {
			l := &Ledger{Dir: dir, Provider: "p", Budget: 10, Before: 1}
			_ = l.Start(2, func() {
				mu.Lock()
				defer mu.Unlock()
				started++
				v := Live{Provider: "p", Label: "a", Suite: "s", Task: "t", N: i, PID: os.Getpid(), Held: 2}
				if err := Save(LivePath(dir, v), v); err != nil {
					t.Error(err)
				}
			})
		})
	}
	wg.Wait()
	if started != 2 {
		t.Fatal("started", started, "with $5 free at $2 each")
	}
	l := &Ledger{Dir: dir, Provider: "p", Budget: 10, Before: 1}
	if spent, held := l.Spent(); spent != 5 || held != 4 {
		t.Fatal(spent, held)
	}
	if l.Over() != nil {
		t.Fatal("over budget at $5 of $10")
	}
	if err := Save(Path(dir, "a", "s", "u", 0), Attempt{Provider: "p", USD: 5}); err != nil {
		t.Fatal(err)
	}
	if l.Over() == nil {
		t.Fatal("not over budget at $10 of $10")
	}
	ran := false
	if err := l.Start(0, func() { ran = true }); err != nil || !ran {
		t.Fatal("a free model was stopped by the budget")
	}
}
