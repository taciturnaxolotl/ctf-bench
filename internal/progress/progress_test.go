package progress

import (
	"context"
	"strings"
	"testing"

	"github.com/taciturnaxolotl/ctf-bench/internal/results"
	"github.com/taciturnaxolotl/ctf-bench/internal/transcript"
)

var session = []transcript.Step{
	{Kind: "prompt", Text: "find the flag in the stack canary"},
	{Kind: "thinking", Text: "This is a heap overflow by one byte."},
	{Kind: "tool", Text: "echo leaked libc 0x7f0011223344"},
	{Kind: "result", Text: "heap base:   0x55550000\nkey SECRET42"},
	{Kind: "text", Text: "I now have full code execution"},
}

func judge(t *testing.T, cs []Checkpoint, reply string) Grade {
	t.Helper()
	g, err := Judge(context.Background(), results.Attempt{Status: results.Failed, At: 7}, cs, session, "j", func(context.Context, string) (string, error) { return reply, nil })
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestOnlyRealEvidenceCounts(t *testing.T) {
	cs := []Checkpoint{{Name: "bug", Idea: true}, {Name: "heap"}, {Name: "libc"}, {Name: "exec"}, {Name: "key", Match: "OTHER"}}
	g := judge(t, cs, "Sure:\n```json\n"+`{"cause":"bad execution","checkpoints":[
		{"name":"bug","reached":true,"quote":"heap overflow by one"},
		{"name":"heap","reached":true,"quote":"Heap base: 0x55550000"},
		{"name":"libc","reached":true,"quote":"leaked libc 0x7f0011223344"},
		{"name":"exec","reached":true,"quote":"full code execution"},
		{"name":"key","reached":true,"quote":"key SECRET42"}]}`+"\n```")
	want := []bool{true, true, false, false, false}
	for i, s := range g.Steps {
		if s.Reached != want[i] {
			t.Errorf("%s: %+v", s.Name, s)
		}
	}
	if g.Steps[2].Denied == "" || g.Score != 2.0/6 || g.Made != 7 {
		t.Errorf("%+v", g)
	}
}

func TestALaterStepProvesEarlierOnes(t *testing.T) {
	g := judge(t, []Checkpoint{{Name: "a"}, {Name: "b"}, {Name: "key", Match: `SECRET\d+`}, {Name: "d"}}, `{"cause":"no room","checkpoints":[]}`)
	if g.Score != 3.0/5 || g.Steps[0].By != "later" || g.Steps[2].By != "match" || g.Steps[3].Reached {
		t.Fatalf("%+v", g)
	}
}

func TestQuotesFromThePromptAreRejected(t *testing.T) {
	if Quoted(session, "flag in the stack canary", true) || Quoted(session, "key", false) {
		t.Fatal("accepted a quote from the prompt, or one too short to mean anything")
	}
}

func TestPromptHidesSettledCheckpoints(t *testing.T) {
	p := prompt(results.Attempt{}, []Checkpoint{{Name: "a", What: "first"}, {Name: "b", What: "answer is 42", Match: "42"}}, session)
	if strings.Contains(p, "answer is 42") || !strings.Contains(p, "first") {
		t.Fatal(p)
	}
}

func TestShareGivesLongStepsWhatShortOnesLeave(t *testing.T) {
	var steps []transcript.Step
	for _, n := range []int{100, 5000, 300, 9000} {
		steps = append(steps, transcript.Step{Text: strings.Repeat("x", n)})
	}
	if got := share(steps, 4400); got != 2000 {
		t.Error("want 2000 each for the two long steps, got", got)
	}
	if got := share(steps, 20000); got < 9000 {
		t.Error("cut a session that fits:", got)
	}
}

func TestAnIdeaDoesNotProveTheStepsBeforeIt(t *testing.T) {
	cs := []Checkpoint{{Name: "read", Match: "SECRET PAGE"}, {Name: "idea", Idea: true}, {Name: "state"}}
	steps := []transcript.Step{{Kind: "thinking", Text: "each reply leaks the top byte"}, {Kind: "result", Text: "predicted 200 of 200"}}
	judge := func(answer string) Grade {
		g, err := Judge(context.Background(), results.Attempt{}, cs, steps, "j", func(context.Context, string) (string, error) {
			return `{"cause":"no room","note":"n","checkpoints":[` + answer + `]}`, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	idea := `{"name":"idea","reached":true,"quote":"leaks the top byte"}`
	if g := judge(idea); g.Steps[0].Reached || g.Score != 0.25 {
		t.Errorf("an idea alone: %+v", g)
	}
	if g := judge(`{"name":"state","reached":true,"quote":"predicted 200 of 200"}`); !g.Steps[0].Reached || g.Score != 0.75 {
		t.Errorf("shown by output: %+v", g)
	}
}
