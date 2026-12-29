// Package server runs a local model server while its model is playing.
package server

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// Turn is the right to use one address. Runs in other terminals wait for it.
type Turn struct {
	addr string
	lock *os.File
	cmd  *exec.Cmd
	line string
	done chan struct{}
}

// Take waits until no other run is using the server at rawURL and nothing else
// is listening there. say is told once if it has to wait.
func Take(ctx context.Context, dir, rawURL string, say func(string)) (*Turn, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, strings.ReplaceAll(u.Host, ":", "-")+".lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	t := &Turn{addr: u.Host, lock: f}
	told := false
	for {
		if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil {
			if !listening(t.addr) {
				return t, nil
			}
			_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		}
		if !told {
			say("waiting for " + u.Host + " to be free")
			told = true
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

func listening(addr string) bool {
	c, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

// Serve runs a shell command until ready says it answers. A server already
// running the same command is kept, so a model can play twice on one load.
func (t *Turn) Serve(ctx context.Context, line, logPath string, limit time.Duration, ready func(context.Context) bool) error {
	if t.cmd != nil && t.line == line && t.up() {
		return nil
	}
	t.Stop()
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		return err
	}
	out, err := os.Create(logPath)
	if err != nil {
		return err
	}
	cmd := exec.Command("bash", "-c", line)
	cmd.Stdout, cmd.Stderr = out, out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // So Stop reaches its children.
	err = cmd.Start()
	_ = out.Close()
	if err != nil {
		return err
	}
	done := make(chan struct{})
	t.cmd, t.line, t.done = cmd, line, done
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	for {
		if listening(t.addr) && ready(ctx) {
			return nil
		}
		select {
		case <-ctx.Done():
			t.Stop()
			return fmt.Errorf("the server did not answer in time, see %s", logPath)
		case <-done:
			t.Stop()
			return fmt.Errorf("the server stopped, see %s", logPath)
		case <-time.After(time.Second):
		}
	}
}

func (t *Turn) up() bool {
	select {
	case <-t.done:
		return false
	default:
		return true
	}
}

// Stop ends the server, politely at first.
func (t *Turn) Stop() {
	if t.cmd == nil {
		return
	}
	pid := t.cmd.Process.Pid
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGKILL} {
		_ = syscall.Kill(-pid, sig)
		select {
		case <-t.done:
			_ = syscall.Kill(-pid, syscall.SIGKILL) // Anything it left behind.
			t.cmd = nil
			return
		case <-time.After(20 * time.Second):
		}
	}
	t.cmd = nil
}

// Close stops the server and lets the next run have the address.
func (t *Turn) Close() {
	t.Stop()
	_ = t.lock.Close()
}
