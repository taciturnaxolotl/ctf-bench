package web

import (
	"maps"
	"testing"

	"github.com/taciturnaxolotl/ctf-bench/internal/results"
)

func TestLabelsOfOneModelShareItsShortestName(t *testing.T) {
	got := name([]results.Attempt{{Label: "cc-x", Model: "x-1"}, {Label: "x", Model: "x-1"}, {Label: "old"}}, []results.Live{{Label: "cc-y", Model: "y-1"}})
	want := map[string]string{"cc-x": "x", "x": "x", "old": "old", "cc-y": "cc-y"}
	if !maps.Equal(got, want) {
		t.Fatalf("%v", got)
	}
}

func TestCommonLeavesOutSuitesFewModelsFinished(t *testing.T) {
	at := func(suite, task string, s results.Status) results.Attempt {
		return results.Attempt{Suite: suite, Task: task, Status: s}
	}
	got := common(map[string][]results.Attempt{
		"a": {at("old", "x", results.Solved), at("old", "x", results.Failed), at("old", "y", results.Solved), at("new", "p", results.Solved), at("new", "q", results.Solved)},
		"b": {at("old", "x", results.Failed), at("old", "y", results.Blocked), at("new", "p", results.Solved)},
		"c": {at("new", "p", results.Solved), at("new", "q", results.Infra)},
	})
	if len(got) != 2 || !got["old/x"] || !got["old/y"] {
		t.Fatalf("%v", got)
	}
}
