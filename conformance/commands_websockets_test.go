package conformance

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/nanostack-dev/saltimbanque"
)

func init() {
	register(area{commands: map[string]func(*runner, *args){
		"sockets": (*runner).sockets,
		// next-frame sent|received TEXT is that of the last connection.
		"next-frame": func(r *runner, a *args) {
			r.mu.Lock()
			s := r.socket
			r.mu.Unlock()
			on := s.OnReceived
			if a.next() == "sent" {
				on = s.OnSent
			}
			m, err := saltimbanque.Next(r.ctx, on, nil, nil)
			check(err)
			equal(showMessage(m), unquote(a.next()))
		},
		"mock-socket": (*runner).mockSocket,
		// socket NAME LINE does what a line of mock-socket does, later.
		"socket": func(r *runner, a *args) {
			r.mu.Lock()
			sides := r.routedSockets[a.next()]
			r.mu.Unlock()
			r.actOnSocket(sides, a)
		},
	}, options: map[string]func(string) saltimbanque.ContextOption{
		"base": func(url string) saltimbanque.ContextOption { return saltimbanque.BaseURL(url) },
	}})
}

// sockets notes what the connections of the page do, in the list of events.
func (r *runner) sockets(*args) {
	note := func(text string) { r.record(&r.events, text) }
	r.keep(r.page.OnWebSocket(func(s *saltimbanque.WebSocket) {
		r.mu.Lock()
		r.socket = s
		r.mu.Unlock()
		note("open " + r.socketPath(s.URL()))
		s.OnSent(func(m saltimbanque.WebSocketMessage) { note("sent " + showMessage(m)) })
		s.OnReceived(func(m saltimbanque.WebSocketMessage) { note("received " + showMessage(m)) })
		s.OnError(func(text string) { note("error " + text) })
		s.OnClose(func(s *saltimbanque.WebSocket) { note(fmt.Sprint("close ", s.Closed())) })
	}))
}

func (r *runner) socketPath(url string) string { return strings.TrimPrefix(url, r.server.WS) }

func showMessage(m saltimbanque.WebSocketMessage) string {
	text := m.Text()
	if m.Binary {
		text = "binary " + text
	}
	if len(text) > 100 {
		return fmt.Sprintf("%d characters", len(text))
	}
	return text
}

// mockSocket is mock-socket page|context PATTERN [name=] with a block of lines:
//
//	note TEXT
//	is SIDE {"path", "protocols"}
//	connect                         to the server
//	send SIDE TEXT                  binary:TEXT for bytes
//	close SIDE [CODE [REASON]]
//	messages SIDE {"text": what}    what to do with a message from this side: "SIDE" passes it
//	                                on, "SIDE TEXT" sends this there, "note" notes it, "" drops
//	                                it. "*" is for all others
//	closed SIDE [SIDE]              note the end of this side, and close the other one
//
// A SIDE is page or server.
func (r *runner) mockSocket(a *args) {
	add := r.page.RouteWebSocket
	if r.onContext(a) {
		add = r.context.RouteWebSocket
	}
	var pattern any = unquote(a.next())
	if text, ok := strings.CutPrefix(pattern.(string), "regex:"); ok {
		pattern = matcher(text)
	}
	name, _ := a.option("name").(string)
	lines, err := parseLines(strings.Split(a.rest(), "\n"), 1)
	check(err)
	l, err := add(r.ctx, pattern, func(page *saltimbanque.WebSocketRoute) {
		sides := map[string]*saltimbanque.WebSocketRoute{"page": page}
		r.mu.Lock()
		if r.routedSockets == nil {
			r.routedSockets = map[string]map[string]*saltimbanque.WebSocketRoute{}
		}
		r.routedSockets[name] = sides
		r.mu.Unlock()
		for _, line := range lines {
			if err := attempt(func() { r.actOnSocket(sides, &args{text: line.text}) }); err != nil {
				r.record(&r.events, "wrong: "+err.Error())
			}
		}
	})
	check(err)
	r.keep(l)
}

func (r *runner) actOnSocket(sides map[string]*saltimbanque.WebSocketRoute, a *args) {
	note := func(text string) { r.record(&r.events, text) }
	side := func(name string) *saltimbanque.WebSocketRoute {
		r.mu.Lock()
		defer r.mu.Unlock()
		return sides[name]
	}
	send := func(to, text string) {
		if text, binary := strings.CutPrefix(text, "binary:"); binary {
			side(to).SendBinary([]byte(text))
			return
		}
		side(to).SendText(text)
	}
	switch word := a.next(); word {
	case "note":
		note(unquote(a.rest()))
	case "is":
		from, protocols := side(a.next()), []any{}
		for _, name := range from.Protocols() {
			protocols = append(protocols, name)
		}
		equal(map[string]any{"path": r.socketPath(from.URL()), "protocols": protocols}, parseJSON(a.next()))
	case "connect":
		server := side("page").ConnectToServer()
		r.mu.Lock()
		sides["server"] = server
		r.mu.Unlock()
	case "send":
		to := a.next()
		send(to, unquote(a.next()))
	case "close":
		closing, code := side(a.next()), 0
		if !a.empty() {
			code = atoi(a.next())
		}
		closing.Close(code, unquote(a.rest()))
	case "messages":
		from, table := a.next(), map[string]string{}
		check(json.Unmarshal([]byte(a.next()), &table))
		side(from).HandleMessage(func(m saltimbanque.WebSocketMessage) {
			what, known := table[m.Text()]
			if !known {
				what = table["*"]
			}
			to, text, given := strings.Cut(what, " ")
			switch {
			case what == "note":
				note(from + " " + showMessage(m))
			case given:
				send(to, text)
			case to != "":
				side(to).Send(m)
			}
		})
	case "closed":
		from, to := a.next(), ""
		if !a.empty() {
			to = a.next()
		}
		side(from).HandleClose(func(code int, reason string) {
			note(strings.TrimSpace(fmt.Sprint(from, " closed ", code, " ", reason)))
			if to != "" {
				side(to).Close(code, reason)
			}
		})
	default:
		failf("a WebSocket does not know %q", word)
	}
}
