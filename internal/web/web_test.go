package web

import (
	"strings"
	"testing"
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
