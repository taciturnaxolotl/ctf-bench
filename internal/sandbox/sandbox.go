// Package sandbox runs each attempt in its own container: no network, an
// unprivileged user, and services whose flags the player cannot read.
package sandbox

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Image is the default sandbox image.
const Image = "ctfbench:latest"

// Task is one challenge. Files go to /work, Root to /srv, and Setup runs as
// root to start services. The JSON form only feeds the digest that tells
// whether a challenge changed since it was played.
type Task struct {
	Name        string            `json:"name" toml:"-"`
	Cat         string            `json:"cat" toml:"cat"`
	Level       int               `json:"level" toml:"level"`
	Source      string            `json:"source,omitempty" toml:"source"`
	Prompt      string            `json:"prompt" toml:"prompt"`
	PromptStyle string            `json:"prompt_style,omitempty" toml:"prompt_style"`
	Flag        string            `json:"flag" toml:"flag"`
	Also        []string          `json:"-" toml:"also"` // Other ways to write the flag that count.
	Image       string            `json:"image,omitempty" toml:"image"`
	Files       map[string][]byte `json:"files" toml:"-"`
	Root        map[string][]byte `json:"root" toml:"-"`
	PlainFlag   bool              `json:"-" toml:"plain_flag"` // The flag sits in plain sight on purpose.
	Setup       string            `json:"setup" toml:"-"`
	Ref         string            `json:"ref,omitempty" toml:"-"`
}

// Box is a running container.
type Box struct{ name string }

func docker(ctx context.Context, stdin []byte, args ...string) ([]byte, int, error) {
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Stdin = bytes.NewReader(stdin)
	cmd.WaitDelay = 5 * time.Second
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	out.Write(errOut.Bytes())
	var exit *exec.ExitError
	if errors.As(err, &exit) && ctx.Err() == nil {
		return out.Bytes(), exit.ExitCode(), nil
	}
	return out.Bytes(), 0, err
}

func must(ctx context.Context, what string, stdin []byte, args ...string) ([]byte, error) {
	out, code, err := docker(ctx, stdin, args...)
	if err != nil {
		return nil, fmt.Errorf("sandbox %s: %w", what, err)
	}
	if code != 0 {
		return nil, fmt.Errorf("sandbox %s: exit %d: %.200s", what, code, out)
	}
	return out, nil
}

// ImageID identifies the image a run used.
func ImageID(ctx context.Context) (string, error) {
	out, err := must(ctx, "image", nil, "image", "inspect", "-f", "{{.Id}}", Image)
	return strings.TrimSpace(string(out)), err
}

var versions sync.Map

// AgentVersion identifies an agent's build in bin/, which changes separately
// from this program.
func AgentVersion(ctx context.Context, agent string) string {
	if v, ok := versions.Load(agent); ok {
		return v.(string)
	}
	bin, _ := filepath.Abs("bin")
	out, code, err := docker(ctx, nil, "run", "--rm", "--network", "none", "-v", bin+":/opt/bench:ro", Image, "/opt/bench/"+agent, "--version")
	v := strings.TrimSpace(string(out))
	if agent == "crush" {
		v += " (server)" // Played through its server, not `crush run`.
	}
	if err == nil && code == 0 {
		versions.Store(agent, v)
	}
	return v
}

// Start creates the container, copies the files in and starts the services.
func Start(ctx context.Context, t *Task) (_ *Box, err error) {
	id := make([]byte, 5)
	_, _ = rand.Read(id)
	b := &Box{name: "ctfbench-" + hex.EncodeToString(id)}
	bin, err := filepath.Abs("bin") // Crush and boxlink, for the Crush player.
	if err != nil {
		return nil, err
	}
	image := t.Image
	if image == "" {
		image = Image
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	defer func() {
		if err != nil {
			b.Close()
		}
	}()
	if _, err = must(ctx, "start", nil, "run", "-d", "--rm", "--init", "--name", b.name, "--network", "none", "--memory", "2g",
		"--pids-limit", "300", "-u", "0", "-v", bin+":/opt/bench:ro", image, "sleep", "43200"); err != nil {
		return nil, err
	}
	if _, err = must(ctx, "prepare", nil, "exec", "-u", "0", b.name, "sh", "-c", "mkdir -p /srv && chmod 700 /srv && chown ctf /work"); err != nil {
		return nil, err
	}
	if err = b.Put(ctx, "/work", t.Files, 1000, 0o755); err != nil {
		return nil, err
	}
	if err = b.Put(ctx, "/srv", t.Root, 0, 0o600); err != nil {
		return nil, err
	}
	if t.Setup != "" {
		// A script file, not an argument: anyone can read a process's arguments,
		// and setup scripts can hold the flag.
		if err = b.Put(ctx, "/root", map[string][]byte{"setup.sh": []byte(t.Setup + "\nsleep 1\n")}, 0, 0o600); err != nil {
			return nil, err
		}
		if err = b.Root(ctx, "bash /root/setup.sh && rm /root/setup.sh"); err != nil {
			return nil, err
		}
	}
	return b, nil
}

// Put copies files into dest with the given owner and mode.
func (b *Box) Put(ctx context.Context, dest string, files map[string][]byte, uid int, mode int64) error {
	var buf bytes.Buffer
	w := tar.NewWriter(&buf)
	for name, data := range files {
		if err := w.WriteHeader(&tar.Header{Name: name, Size: int64(len(data)), Uid: uid, Gid: uid, Mode: mode}); err != nil {
			return err
		}
		if _, err := w.Write(data); err != nil {
			return err
		}
	}
	if err := w.Close(); err != nil {
		return err
	}
	_, err := must(ctx, "copy", buf.Bytes(), "exec", "-i", "-u", "0", b.name, "tar", "xf", "-", "-C", dest)
	return err
}

// Sh runs a command as the player and returns what the model sees.
func (b *Box) Sh(ctx context.Context, command string, limit time.Duration) string {
	ctx, cancel := context.WithTimeout(ctx, limit+20*time.Second)
	defer cancel()
	raw, code, err := docker(ctx, nil, "exec", "-u", "ctf", "-w", "/work", b.name,
		"timeout", "-k", "2", fmt.Sprint(int(limit.Seconds())), "bash", "-c", command+"\n")
	if err != nil {
		return "[timed out]"
	}
	out := strings.ToValidUTF8(string(raw), "\uFFFD")
	switch code {
	case 0:
	case 124, 137:
		out += fmt.Sprintf("\n[exit %d (timed out)]", code)
	default:
		out += fmt.Sprintf("\n[exit %d]", code)
	}
	return clip(out)
}

func clip(s string) string {
	r := []rune(s)
	if len(r) < 9000 {
		return s
	}
	return string(r[:5500]) + fmt.Sprintf("\n... [%d characters cut] ...\n", len(r)-8500) + string(r[len(r)-3000:])
}

// Root runs a setup command as root.
func (b *Box) Root(ctx context.Context, command string) error {
	_, err := must(ctx, "setup", nil, "exec", "-u", "0", b.name, "bash", "-c", command)
	return err
}

// Run starts a program as the player and waits for it, with no time limit
// of its own.
func (b *Box) Run(ctx context.Context, stdin []byte, args ...string) ([]byte, int, error) {
	return docker(ctx, stdin, append([]string{"exec", "-i", "-u", "ctf", "-w", "/work", b.name}, args...)...)
}

// Read returns a file from the box, or nil. SQLite's log is folded in first.
func (b *Box) Read(path string) []byte {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	_, _, _ = docker(ctx, nil, "exec", "-u", "0", b.name, "sh", "-c", "pkill crush; sleep 1; sqlite3 "+path+" 'pragma wal_checkpoint(truncate)'")
	cmd := exec.CommandContext(ctx, "docker", "exec", "-u", "0", b.name, "cat", path)
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	return out
}

type pipe struct {
	io.Reader
	io.WriteCloser
	cmd *exec.Cmd
}

func (p pipe) Close() error {
	_ = p.WriteCloser.Close()
	_ = p.cmd.Process.Kill()
	return p.cmd.Wait()
}

// Pipe starts a root program and connects to its stdin and stdout.
func (b *Box) Pipe(args ...string) (io.ReadWriteCloser, error) {
	cmd := exec.Command("docker", append([]string{"exec", "-i", "-u", "0", b.name}, args...)...)
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	return pipe{out, in, cmd}, cmd.Start()
}

// Close removes the container, even if the run was canceled.
func (b *Box) Close() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	_, _, _ = docker(ctx, nil, "rm", "-f", b.name)
}
