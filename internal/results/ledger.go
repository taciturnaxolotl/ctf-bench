package results

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
)

// Ledger keeps every run that uses one provider under one budget.
type Ledger struct {
	Dir      string
	Provider string
	Budget   float64 // Dollars. Zero means no limit.
	Before   float64 // Spent on attempts that are no longer saved.

	mu   sync.Mutex
	seen map[string]entry
}

type entry struct {
	mtime    int64
	usd      float64
	provider string
}

// Spent is the cost of all saved attempts and those in progress, which count
// for at least what was set aside for them.
func (l *Ledger) Spent() (spent, held float64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.seen == nil {
		l.seen = map[string]entry{}
	}
	spent = l.Before
	paths, _ := filepath.Glob(filepath.Join(l.Dir, "*", "*", "*.json"))
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil || filepath.Base(filepath.Dir(filepath.Dir(p)))[0] == '.' {
			continue
		}
		e, ok := l.seen[p]
		if !ok || e.mtime != info.ModTime().UnixNano() {
			a, err := Read(p)
			if err != nil {
				continue
			}
			e = entry{info.ModTime().UnixNano(), a.USD + a.Wasted, a.Provider}
			l.seen[p] = e
		}
		if e.provider == l.Provider {
			spent += e.usd
		}
	}
	paths, _ = filepath.Glob(filepath.Join(l.Dir, ".live", "*.json"))
	for _, p := range paths {
		data, err := os.ReadFile(p)
		var v Live
		if err != nil || json.Unmarshal(data, &v) != nil || v.Provider != l.Provider || !Alive(v.PID) {
			continue
		}
		spent += v.USD
		held += max(0, v.Held-v.USD)
	}
	return spent, held
}

// Start runs begin if the budget has room for an attempt that may cost need.
// begin must save the attempt's live file, so the next one to ask sees it.
func (l *Ledger) Start(need float64, begin func()) error {
	if l.Budget <= 0 || need <= 0 {
		begin()
		return nil
	}
	if err := os.MkdirAll(l.Dir, 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(l.Dir, ".budget-"+l.Provider+".lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	if spent, held := l.Spent(); spent+held+need > l.Budget {
		return fmt.Errorf("%s budget: $%.2f of $%.2f is spent, $%.2f is set aside and this may cost $%.2f", l.Provider, spent, l.Budget, held, need)
	}
	begin()
	return nil
}

// Over reports whether the budget is gone.
func (l *Ledger) Over() error {
	if l.Budget <= 0 {
		return nil
	}
	if spent, _ := l.Spent(); spent >= l.Budget {
		return fmt.Errorf("%s budget: $%.2f of $%.2f is spent", l.Provider, spent, l.Budget)
	}
	return nil
}
