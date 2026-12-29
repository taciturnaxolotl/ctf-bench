// Command boxlink runs inside a sandbox that has no network. It listens on
// loopback and carries each connection to the runner over stdin and stdout.
package main

import (
	"io"
	"log"
	"net"
	"os"

	"github.com/hashicorp/yamux"
)

type stdio struct{}

func (stdio) Read(p []byte) (int, error)  { return os.Stdin.Read(p) }
func (stdio) Write(p []byte) (int, error) { return os.Stdout.Write(p) }
func (stdio) Close() error                { return os.Stdin.Close() }

func main() {
	conf := yamux.DefaultConfig()
	conf.EnableKeepAlive = false
	mux, err := yamux.Client(stdio{}, conf)
	if err != nil {
		log.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:47811")
	if err != nil {
		log.Fatal(err)
	}
	go func() {
		<-mux.CloseChan()
		os.Exit(0)
	}()
	for {
		c, err := l.Accept()
		if err != nil {
			log.Fatal(err)
		}
		go func() {
			defer c.Close()
			s, err := mux.OpenStream()
			if err != nil {
				return
			}
			defer s.Close()
			go func() {
				_, _ = io.Copy(s, c)
				_ = s.Close()
			}()
			_, _ = io.Copy(c, s)
		}()
	}
}
