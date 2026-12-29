// Package suite loads challenges from packs. A challenge is a folder:
//
//	packs/PACK/SUITE/CHALLENGE/
//	  task.toml   category, flag and prompt
//	  files/      given to the player in /work
//	  root/       only root can read these, in /srv
//	  setup.sh    run as root to start services
//	  solve.py    prints the flag, for check
package suite

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/BurntSushi/toml"

	"github.com/taciturnaxolotl/ctf-bench/internal/sandbox"
)

// Load reads the suite called name from whichever pack has it.
func Load(packs, name string) ([]*sandbox.Task, error) {
	found, err := filepath.Glob(filepath.Join(packs, "*", name, "*", "task.toml"))
	if err != nil {
		return nil, err
	}
	var tasks []*sandbox.Task
	home := ""
	for _, f := range found {
		dir := filepath.Dir(f)
		if home == "" {
			home = filepath.Dir(dir)
		}
		if filepath.Dir(dir) != home {
			return nil, fmt.Errorf("suite %q is in both %s and %s", name, home, filepath.Dir(dir))
		}
		t, err := read(dir)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", dir, err)
		}
		tasks = append(tasks, t)
	}
	if len(tasks) == 0 {
		return nil, fmt.Errorf("no suite %q in %s", name, packs)
	}
	return tasks, nil
}

func read(dir string) (*sandbox.Task, error) {
	t := &sandbox.Task{Name: filepath.Base(dir)}
	meta, err := toml.DecodeFile(filepath.Join(dir, "task.toml"), t)
	if err != nil {
		return nil, err
	}
	if extra := meta.Undecoded(); len(extra) > 0 {
		return nil, fmt.Errorf("task.toml: unknown field %s", extra[0])
	}
	if t.Flag == "" || t.Prompt == "" {
		return nil, errors.New("task.toml needs a flag and a prompt")
	}
	if t.Files, err = tree(filepath.Join(dir, "files")); err != nil {
		return nil, err
	}
	if t.Root, err = tree(filepath.Join(dir, "root")); err != nil {
		return nil, err
	}
	if t.Setup, err = text(filepath.Join(dir, "setup.sh")); err != nil {
		return nil, err
	}
	t.Ref, err = text(filepath.Join(dir, "solve.py"))
	return t, err
}

// text reads an optional file.
func text(path string) (string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return string(data), err
}

// tree reads an optional folder.
func tree(root string) (map[string][]byte, error) {
	files := map[string][]byte{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if path == root && errors.Is(err, fs.ErrNotExist) {
			return fs.SkipAll
		}
		if err != nil || d.IsDir() || d.Name() == ".DS_Store" {
			return err
		}
		name, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(name)], err = os.ReadFile(path)
		return err
	})
	return files, err
}
