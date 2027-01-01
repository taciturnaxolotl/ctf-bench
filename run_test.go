package main

import (
	"testing"

	"github.com/BurntSushi/toml"

	"github.com/taciturnaxolotl/ctf-bench/internal/provider"
	"github.com/taciturnaxolotl/ctf-bench/internal/results"
	"github.com/taciturnaxolotl/ctf-bench/internal/sandbox"
)

func TestPlan(t *testing.T) {
	var conf provider.Config
	if _, err := toml.Decode(`
[providers.cloud]
url = "http://cloud"
jobs = 6
[providers.mac]
url = "http://mac"
[models.a]
provider = "cloud"
[models.b]
provider = "cloud"
[models.x]
provider = "mac"
serve = "x"
[models.y]
provider = "mac"
serve = "y"
`, &conf); err != nil {
		t.Fatal(err)
	}
	o := options{dir: t.TempDir(), attempts: 1, jobs: 4, lim: results.DefaultLimits}
	tasks := []job{{suite: "s", task: &sandbox.Task{Name: "one"}}, {suite: "s", task: &sandbox.Task{Name: "two"}}}
	saved := results.Attempt{Label: "a", Suite: "s", Task: "one", Status: results.Solved, Agent: "v1", Effort: "default", Limits: o.lim, Digest: digest(*tasks[0].task)}
	if err := results.Save(results.Path(o.dir, "a", "s", "one", 0), saved); err != nil {
		t.Fatal(err)
	}
	lanes, _, err := plan(o, conf, tasks, "v1", []string{"a", "b", "x", "y"})
	if err != nil {
		t.Fatal(err)
	}
	// One provider's models share a pool. Models we serve take turns.
	if len(lanes) != 2 || len(lanes[0].turns) != 1 || len(lanes[1].turns) != 2 {
		t.Fatalf("%+v", lanes)
	}
	if pool := lanes[0].turns[0]; pool.workers != 6 || len(pool.jobs) != 3 || lanes[0].Waiting["a"] != 1 {
		t.Fatalf("the saved attempt was not skipped: %+v", pool)
	}
	if lanes[1].turns[0].model == nil || lanes[1].Key != "http://mac" {
		t.Fatalf("%+v", lanes[1])
	}
	if _, _, err := plan(o, conf, tasks, "v2", []string{"a"}); err == nil {
		t.Fatal("a new Crush version was mixed in without -replay")
	}
	o.replay = true
	if lanes, _, err = plan(o, conf, tasks, "v2", []string{"a"}); err != nil || lanes[0].Waiting["a"] != 2 {
		t.Fatalf("%v %+v", err, lanes)
	}
}
