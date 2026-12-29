package results

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestStoreFollowsFiles(t *testing.T) {
	dir := t.TempDir()
	a := Attempt{
		Label: "m", Suite: "s", Task: "t", Cat: "pwn", Status: Failed, Why: "gave up", Turns: 3, Output: 70, USD: 0.25, At: 5, Limits: Limits{Turns: 1, Tokens: 2, Reply: 3},
		Calls: []Call{{At: 1, FirstMS: 10, MS: 1010, Output: 51, Served: "x"}, {At: 2, Error: "HTTP 503"}},
	}
	path := Path(dir, a.Label, a.Suite, a.Task, 0)
	if err := Save(path, a); err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	check := func(want ...Attempt) {
		t.Helper()
		got, err := s.All()
		if err != nil || len(got) != len(want) || (len(want) > 0 && !reflect.DeepEqual(got, want)) {
			t.Fatalf("got %+v, %v\nwant %+v", got, err, want)
		}
	}
	check(a)
	var speed float64
	if err := s.db.QueryRow("SELECT tok_per_s FROM speeds WHERE tok_per_s IS NOT NULL").Scan(&speed); err != nil || speed != 50 {
		t.Fatalf("speed %v, %v", speed, err)
	}
	if changed, err := s.Sync(); changed || err != nil {
		t.Fatalf("nothing changed, but Sync said %v, %v", changed, err)
	}
	a.Status, a.Calls = Solved, a.Calls[:1]
	if err := Save(path, a); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(path, time.Now(), time.Now().Add(time.Second))
	if changed, err := s.Sync(); !changed || err != nil {
		t.Fatalf("Sync missed a change: %v, %v", changed, err)
	}
	check(a)
	if err := os.WriteFile(filepath.Join(filepath.Dir(path), "junk.json"), []byte("[]"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(path)
	if _, err := s.Sync(); err != nil {
		t.Fatal(err)
	}
	check()
}
