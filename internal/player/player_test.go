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

func TestCutOffIsNotGivingUp(t *testing.T) {
	long, stop := results.Call{Finish: "length", Output: 64000}, results.Call{Finish: "stop", Output: 90}
	for _, c := range []struct {
		calls []results.Call
		want  bool
	}{
		{[]results.Call{stop, long}, true},
		{[]results.Call{long, {Error: "HTTP 429"}}, true},
		{[]results.Call{{Finish: "max_tokens", Output: 64000}}, true},
		{[]results.Call{long, stop}, false},
		{[]results.Call{stop, {Finish: "max_tokens", Output: 16}}, false},
		{[]results.Call{{Finish: "length", Output: 40}}, false},
		{nil, false},
	} {
		if got := cutOff(c.calls); got != c.want {
			t.Errorf("%+v: got %v", c.calls, got)
		}
	}
}
