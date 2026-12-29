package suite

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, data := range files {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

const good = "cat = \"web\"\nflag = \"flag{x}\"\nprompt = \"go\"\n"

func TestLoad(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{
		"a/web/one/task.toml": good, "a/web/one/files/src/app.py": "app", "a/web/one/root/flag": "flag{x}",
		"a/web/one/setup.sh": "run", "a/web/one/solve.py": "win", "a/web/two/task.toml": good,
	})
	tasks, err := Load(root, "web")
	if err != nil || len(tasks) != 2 {
		t.Fatal(tasks, err)
	}
	one, two := tasks[0], tasks[1]
	if one.Name != "one" || string(one.Files["src/app.py"]) != "app" || string(one.Root["flag"]) != "flag{x}" || one.Setup != "run" || one.Ref != "win" {
		t.Fatalf("%+v", one)
	}
	if two.Files == nil || len(two.Files) != 0 || two.Setup != "" {
		t.Fatalf("%+v", two)
	}
}

func TestLoadRejects(t *testing.T) {
	for want, files := range map[string]map[string]string{
		"no suite":      {"a/other/one/task.toml": good},
		"in both":       {"a/web/one/task.toml": good, "b/web/one/task.toml": good},
		"unknown field": {"a/web/one/task.toml": good + "promt = \"x\"\n"},
		"needs a flag":  {"a/web/one/task.toml": "prompt = \"go\"\n"},
	} {
		root := t.TempDir()
		write(t, root, files)
		if _, err := Load(root, "web"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q, got %v", want, err)
		}
	}
}
