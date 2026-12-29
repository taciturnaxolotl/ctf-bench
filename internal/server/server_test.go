package server

import (
	"context"
	"net"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func free(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return l.Addr().String()
}

func yes(context.Context) bool { return true }

func TestServeKeepsSwapsAndStops(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("needs python3")
	}
	dir, addr := t.TempDir(), free(t)
	_, port, _ := strings.Cut(addr, ":")
	ctx := context.Background()
	a, err := Take(ctx, dir, "http://"+addr+"/v1", func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	line := "python3 -m http.server --bind 127.0.0.1 " + port
	log := filepath.Join(dir, "log")
	if err := a.Serve(ctx, line, log, time.Minute, yes); err != nil {
		t.Fatal(err)
	}
	pid := a.cmd.Process.Pid
	if err := a.Serve(ctx, line, log, time.Minute, yes); err != nil || a.cmd.Process.Pid != pid {
		t.Fatal("the same command was started again", err)
	}
	if err := a.Serve(ctx, line+" ", log, time.Minute, yes); err != nil || a.cmd.Process.Pid == pid {
		t.Fatal("a different command did not replace the server", err)
	}
	said := ""
	short, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	if _, err := Take(short, dir, "http://"+addr+"/v1", func(s string) { said = s }); err == nil || said == "" {
		t.Fatal("two runs got the same address")
	}
	a.Close()
	if listening(addr) {
		t.Fatal("the server outlived its turn")
	}
	b, err := Take(ctx, dir, "http://"+addr+"/v1", func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	b.Close()
}

func TestServeReportsACrash(t *testing.T) {
	dir := t.TempDir()
	a, err := Take(context.Background(), dir, "http://"+free(t), func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err := a.Serve(context.Background(), "exit 3", filepath.Join(dir, "log"), time.Minute, yes); err == nil || !strings.Contains(err.Error(), "stopped") {
		t.Fatal(err)
	}
}
