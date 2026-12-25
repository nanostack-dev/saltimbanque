// Command serve runs test servers for a program in another language. It reads
// one JSON command per line and writes one JSON answer per line. All servers
// end when standard input does.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

type command struct {
	Seq    int              `json:"seq"` // echoed in the answer
	Op     string           `json:"op"`  // new, handle, release, wait, requests, close
	Server int              `json:"server"`
	Path   string           `json:"path"`
	Route  testserver.Route `json:"route"`
}

type answer struct {
	Seq    int    `json:"seq"`
	Error  string `json:"error,omitempty"`
	Server int    `json:"server,omitempty"`
	Count  int    `json:"count"`
	Prefix string `json:"prefix,omitempty"`
	Cross  string `json:"cross,omitempty"`
	HTTPS  string `json:"https,omitempty"`
	WS     string `json:"ws,omitempty"`
}

type control struct {
	mu      sync.Mutex
	servers map[int]*testserver.Server
	next    int
	out     *json.Encoder
}

func main() {
	if err := run(os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(in io.Reader, out io.Writer) error {
	c := &control{servers: map[int]*testserver.Server{}, out: json.NewEncoder(out)}
	defer c.closeAll()
	lines := bufio.NewScanner(in)
	lines.Buffer(nil, 4<<20)
	var pending sync.WaitGroup
	defer pending.Wait()
	for lines.Scan() {
		var cmd command
		if err := json.Unmarshal(lines.Bytes(), &cmd); err != nil {
			return err
		}
		if cmd.Op == "wait" { // the only one that blocks
			pending.Go(func() { c.reply(cmd) })
			continue
		}
		c.reply(cmd)
	}
	return lines.Err()
}

func (c *control) reply(cmd command) {
	a, err := c.do(cmd)
	a.Seq = cmd.Seq
	if err != nil {
		a.Error = err.Error()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	_ = c.out.Encode(a)
}

func (c *control) do(cmd command) (answer, error) {
	if cmd.Op == "new" {
		return c.open()
	}
	c.mu.Lock()
	s := c.servers[cmd.Server]
	c.mu.Unlock()
	if s == nil {
		return answer{}, fmt.Errorf("no server %d", cmd.Server)
	}
	switch cmd.Op {
	case "handle":
		s.Handle(cmd.Path, cmd.Route)
	case "release":
		s.Release(cmd.Path)
	case "requests":
		return answer{Count: s.Requests(cmd.Path)}, nil
	case "wait":
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		return answer{}, s.WaitRequest(ctx, cmd.Path)
	case "close":
		s.Close()
		c.mu.Lock()
		delete(c.servers, cmd.Server)
		c.mu.Unlock()
	default:
		return answer{}, fmt.Errorf("unknown op %q", cmd.Op)
	}
	return answer{}, nil
}

func (c *control) open() (answer, error) {
	s, err := testserver.New()
	if err != nil {
		return answer{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.next++
	c.servers[c.next] = s
	return answer{Server: c.next, Prefix: s.Prefix, Cross: s.Cross, HTTPS: s.HTTPS, WS: s.WS}, nil
}

func (c *control) closeAll() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, s := range c.servers {
		s.Close()
	}
}
