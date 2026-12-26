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
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

type command struct {
	Seq    int              `json:"seq"` // echoed in the answer
	Op     string           `json:"op"`  // new, handle, release, wait, requests, sent, login, proxied, certified, client, close
	Server int              `json:"server"`
	Path   string           `json:"path"`
	Route  testserver.Route `json:"route"`
}

type answer struct {
	Seq    int      `json:"seq"`
	Error  string   `json:"error,omitempty"`
	Server int      `json:"server,omitempty"`
	Count  int      `json:"count"`
	Prefix string   `json:"prefix,omitempty"`
	Cross  string   `json:"cross,omitempty"`
	HTTPS  string   `json:"https,omitempty"`
	WS     string   `json:"ws,omitempty"`
	Socks  string   `json:"socks,omitempty"`
	Hosts  []string `json:"hosts,omitempty"`
	Port   string   `json:"port,omitempty"`
	Cert   string   `json:"cert,omitempty"`
	Key    string   `json:"key,omitempty"`

	Sent http.Header `json:"sent,omitempty"` // the headers of a request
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
	switch cmd.Op {
	case "new":
		return c.open()
	case "client": // its name stands in Path
		cert, key, err := testserver.ClientCert(cmd.Path)
		return answer{Cert: string(cert), Key: string(key)}, err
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
	case "sent":
		return answer{Sent: s.Sent(cmd.Path)}, nil
	case "login": // of the proxies; it stands in Path
		s.ProxyLogin(cmd.Path)
	case "proxied":
		return answer{Hosts: s.Proxied()}, nil
	case "certified": // its words stand in Path
		port, err := s.Certified(strings.Fields(cmd.Path)...)
		return answer{Port: port}, err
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
	return answer{Server: c.next, Prefix: s.Prefix, Cross: s.Cross, HTTPS: s.HTTPS, WS: s.WS, Socks: s.Socks}, nil
}

func (c *control) closeAll() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, s := range c.servers {
		s.Close()
	}
}
