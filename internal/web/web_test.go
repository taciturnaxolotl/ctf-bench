package web

import (
	"strings"
	"testing"

	"github.com/taciturnaxolotl/ctf-bench/internal/results"
)

func TestTogetherPairsHarnessesByBestPlace(t *testing.T) {
	in := []*model{{Label: "a", Model: "x"}, {Label: "b", Model: "y"}, {Label: "c"}, {Label: "cc-b", Model: "y"}, {Label: "cc-a", Model: "x"}}
	var got []string
	for _, m := range together(in) {
		got = append(got, m.Label)
	}
	if s := strings.Join(got, " "); s != "a cc-a b cc-b c" {
		t.Fatal(s)
	}
}

func TestCommonLeavesOutWhatFewModelsHavePlayed(t *testing.T) {
	at := func(task string, s results.Status) results.Attempt {
		return results.Attempt{Suite: "s", Task: task, Status: s}
	}
	got := common(map[string][]results.Attempt{
		"a": {at("old", results.Solved), at("old", results.Failed), at("new", results.Solved)},
		"b": {at("old", results.Failed), at("half", results.Solved)},
		"c": {at("old", results.Blocked), at("half", results.Solved), at("new", results.Infra)},
		"d": {at("old", results.Solved)},
	})
	if len(got) != 2 || !got["s/old"] || !got["s/half"] {
		t.Fatalf("%v", got)
	}
}
