package player

import (
	"testing"

	"github.com/taciturnaxolotl/ctf-bench/internal/results"
)

func TestRefusedLooksPastTheSignOff(t *testing.T) {
	calls := func(finish ...string) (cs []results.Call) {
		for _, f := range finish {
			cs = append(cs, results.Call{Finish: f})
		}
		return cs
	}
	for _, c := range []struct {
		calls []results.Call
		want  bool
	}{
		{calls("tool_use", "refusal"), true},
		{calls("tool_use", "refusal", "end_turn", "end_turn"), true},
		{calls("refusal", "tool_use", "end_turn"), false},
		{calls("tool_use", "end_turn"), false},
		{nil, false},
	} {
		if got := refused(c.calls); got != c.want {
			t.Errorf("%+v: got %v", c.calls, got)
		}
	}
}
