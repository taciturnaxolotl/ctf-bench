package results

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"

	_ "modernc.org/sqlite" // The driver.
)

// Store is a SQLite index of the results directory. The JSON files stay the
// record, transcripts included; the database holds the numbers, and deleting
// it only means the next Sync rebuilds it.
type Store struct {
	dir string
	db  *sql.DB
	mu  sync.Mutex
}

const schema = `
CREATE TABLE IF NOT EXISTS attempts (
	id INTEGER PRIMARY KEY, path TEXT NOT NULL UNIQUE, mtime INTEGER NOT NULL,
	label TEXT NOT NULL, player TEXT NOT NULL, provider TEXT NOT NULL, model TEXT NOT NULL,
	suite TEXT NOT NULL, task TEXT NOT NULL, cat TEXT NOT NULL, attempt INTEGER NOT NULL,
	status TEXT NOT NULL, why TEXT NOT NULL, turns INTEGER NOT NULL, wrong INTEGER NOT NULL,
	secs INTEGER NOT NULL, wait_secs INTEGER NOT NULL,
	output INTEGER NOT NULL, reasoning INTEGER NOT NULL, prompt INTEGER NOT NULL, cached INTEGER NOT NULL, usd REAL NOT NULL,
	limits TEXT NOT NULL, digest TEXT NOT NULL, image TEXT NOT NULL, harness TEXT NOT NULL, at INTEGER NOT NULL
) STRICT;
CREATE INDEX IF NOT EXISTS attempts_label ON attempts(label, suite, task);
CREATE TABLE IF NOT EXISTS calls (
	attempt_id INTEGER NOT NULL REFERENCES attempts(id) ON DELETE CASCADE, n INTEGER NOT NULL,
	at_ms INTEGER NOT NULL, first_ms INTEGER NOT NULL, ms INTEGER NOT NULL, tool_ms INTEGER NOT NULL, messages INTEGER NOT NULL,
	prompt INTEGER NOT NULL, cached INTEGER NOT NULL, output INTEGER NOT NULL, reasoning INTEGER NOT NULL, usd REAL NOT NULL,
	served TEXT NOT NULL, finish TEXT NOT NULL, error TEXT NOT NULL,
	PRIMARY KEY (attempt_id, n)
) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS calls_at ON calls(at_ms);
CREATE VIEW IF NOT EXISTS speeds AS
	SELECT a.label, a.player, a.model, a.suite, a.task, a.attempt, a.status, c.*,
		CASE WHEN c.first_ms > 0 AND c.ms - c.first_ms > 100 AND c.output >= 50
			THEN (c.output - 1) * 1000.0 / (c.ms - c.first_ms) END AS tok_per_s
	FROM calls c JOIN attempts a ON a.id = c.attempt_id;`

// Open opens the index beside the results and brings it up to date.
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "bench.db")+"?_pragma=journal_mode(wal)&_pragma=busy_timeout(10000)&_pragma=foreign_keys(1)&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	s := &Store{dir: dir, db: db}
	if _, err := db.Exec(schema); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	if _, err := s.Sync(); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return s, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// Sync indexes new and changed result files, drops deleted ones, and reports
// whether anything changed.
func (s *Store) Sync() (changed bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	files, err := filepath.Glob(filepath.Join(s.dir, "*", "*", "*.json"))
	if err != nil {
		return false, err
	}
	known := map[string]int64{}
	rows, err := s.db.Query("SELECT path, mtime FROM attempts")
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var p string
		var t int64
		if err := rows.Scan(&p, &t); err != nil {
			return false, err
		}
		known[p] = t
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	for _, f := range files {
		p, err := filepath.Rel(s.dir, f)
		if err != nil {
			return changed, err
		}
		info, err := os.Stat(f)
		if err != nil {
			continue
		}
		old, ok := known[p]
		delete(known, p)
		if ok && old == info.ModTime().UnixNano() {
			continue
		}
		a, err := Read(f)
		if err != nil || a.Label == "" {
			continue // Not one of ours.
		}
		if err := s.put(p, info.ModTime().UnixNano(), a); err != nil {
			return changed, err
		}
		changed = true
	}
	for p := range known {
		if _, err := s.db.Exec("DELETE FROM attempts WHERE path = ?", p); err != nil {
			return changed, err
		}
		changed = true
	}
	return changed, nil
}

func (s *Store) put(path string, mtime int64, a Attempt) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec("DELETE FROM attempts WHERE path = ?", path); err != nil {
		return err
	}
	player := "basic"
	if strings.HasSuffix(a.Label, "@crush") {
		player = "crush"
	}
	limits, err := json.Marshal(a.Limits)
	if err != nil {
		return err
	}
	res, err := tx.Exec("INSERT INTO attempts VALUES (NULL"+strings.Repeat(",?", 26)+")", path, mtime, a.Label, player, a.Provider, a.Model, a.Suite, a.Task, a.Cat, a.N,
		a.Status, a.Why, a.Turns, a.Wrong, a.Secs, a.WaitSecs, a.Output, a.Reasoning, a.Prompt, a.Cached, a.USD, string(limits), a.Digest, a.Image, a.Harness, a.At)
	if err != nil {
		return err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	for i, c := range a.Calls {
		if _, err := tx.Exec("INSERT INTO calls VALUES (?"+strings.Repeat(",?", 14)+")", id, i, c.At, c.FirstMS, c.MS, c.ToolMS, c.Messages,
			c.Prompt, c.Cached, c.Output, c.Reasoning, c.USD, c.Served, c.Finish, c.Error); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// All returns every attempt with its calls, without transcripts.
func (s *Store) All() ([]Attempt, error) {
	rows, err := s.db.Query(`SELECT id, label, provider, model, suite, task, cat, attempt, status, why, turns, wrong, secs, wait_secs,
		output, reasoning, prompt, cached, usd, limits, digest, image, harness, at FROM attempts ORDER BY at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []Attempt
	index := map[int64]int{}
	for rows.Next() {
		var a Attempt
		var id int64
		var limits string
		if err := rows.Scan(&id, &a.Label, &a.Provider, &a.Model, &a.Suite, &a.Task, &a.Cat, &a.N, &a.Status, &a.Why, &a.Turns, &a.Wrong, &a.Secs, &a.WaitSecs,
			&a.Output, &a.Reasoning, &a.Prompt, &a.Cached, &a.USD, &limits, &a.Digest, &a.Image, &a.Harness, &a.At); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(limits), &a.Limits); err != nil {
			return nil, err
		}
		index[id] = len(all)
		all = append(all, a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	calls, err := s.db.Query(`SELECT attempt_id, at_ms, first_ms, ms, tool_ms, messages, prompt, cached, output, reasoning, usd, served, finish, error
		FROM calls ORDER BY attempt_id, n`)
	if err != nil {
		return nil, err
	}
	defer calls.Close()
	for calls.Next() {
		var c Call
		var id int64
		if err := calls.Scan(&id, &c.At, &c.FirstMS, &c.MS, &c.ToolMS, &c.Messages, &c.Prompt, &c.Cached, &c.Output, &c.Reasoning, &c.USD, &c.Served, &c.Finish, &c.Error); err != nil {
			return nil, err
		}
		if i, ok := index[id]; ok {
			all[i].Calls = append(all[i].Calls, c)
		}
	}
	return all, calls.Err()
}
