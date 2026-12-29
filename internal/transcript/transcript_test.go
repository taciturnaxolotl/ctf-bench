package transcript

import (
	"database/sql"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

var want = []Step{
	{Kind: "prompt", Text: "go"},
	{Kind: "thinking", Text: "hmm"},
	{Kind: "tool", Name: "bash", Text: "ls <a> && id"},
	{Kind: "error", Text: "nope"},
	{Kind: "text", Text: "done"},
}

func TestCrush(t *testing.T) {
	base := filepath.Join(t.TempDir(), "a")
	db, err := sql.Open("sqlite", base+".db")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE messages (role TEXT, parts TEXT, created_at INTEGER);
		INSERT INTO messages VALUES
		('user', '[{"type":"text","data":{"text":"go"}},{"type":"finish","data":{"reason":"stop"}}]', 1),
		('assistant', '[{"type":"reasoning","data":{"thinking":"hmm"}},{"type":"tool_call","data":{"name":"bash","input":"{\"command\":\"ls <a> && id\"}"}}]', 2),
		('tool', '[{"type":"tool_result","data":{"content":"nope","is_error":true}}]', 2),
		('assistant', '[{"type":"text","data":{"text":"done"}}]', 3)`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	if got, err := Read(base); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestClaude(t *testing.T) {
	base := filepath.Join(t.TempDir(), "a")
	lines := []string{
		`{"type":"user","message":{"role":"user","content":"go"}}`,
		`{"type":"api-request","message":{"role":"user","content":"skip"}}`,
		`{"type":"user","isMeta":true,"message":{"role":"user","content":"skip"}}`,
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"thinking","thinking":"hmm"},{"type":"tool_use","name":"bash","input":{"command":"ls <a> && id"}}]}}`,
		`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","is_error":true,"content":[{"type":"text","text":"nope"}]}]}}`,
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"done"}]}}`,
		`{"type":"assis`,
	}
	if err := os.WriteFile(base+".jsonl", []byte(strings.Join(lines, "\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := Read(base); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestMissingIsEmpty(t *testing.T) {
	if got, err := Read(filepath.Join(t.TempDir(), "none")); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
}
