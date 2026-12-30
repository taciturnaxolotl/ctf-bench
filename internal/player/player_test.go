package player

import (
	"encoding/json"
	"testing"

	"github.com/taciturnaxolotl/ctf-bench/internal/provider"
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

func TestCrushIsToldWhetherTheModelSees(t *testing.T) {
	for _, want := range []bool{true, false} {
		var c struct {
			Providers map[string]struct {
				Models []struct {
					Capabilities struct{ Vision bool }
				}
			}
		}
		if err := json.Unmarshal(crushConfig(&provider.Model{ID: "m", Vision: want}, results.Limits{}), &c); err != nil {
			t.Fatal(err)
		}
		if got := c.Providers["bench"].Models[0].Capabilities.Vision; got != want {
			t.Errorf("got %v, want %v", got, want)
		}
	}
}
