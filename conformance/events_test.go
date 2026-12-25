package conformance

import (
	"cmp"
	"fmt"
	"strconv"
	"strings"

	"github.com/nanostack-dev/saltimbanque"
)

func init() { register(area{commands: listenCommands, events: events}) }

var listenCommands = map[string]func(*runner, *args){
	"listen": (*runner).listen,
	"unlisten": func(r *runner, _ *args) {
		for _, l := range r.listeners {
			l.Stop()
		}
	},
	"events": func(r *runner, a *args) { equal(r.recorded(&r.events), matcher(a.next())) },
	"soon-events": func(r *runner, a *args) {
		r.soonEqual(matcher(a.next()), func() any { return r.recorded(&r.events) })
	},
	"forget": func(r *runner, _ *args) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.events = nil
	},
	// history console|errors|requests [since] JSON
	//
	// Of the requests it is only the number, the first and the last one.
	"history": func(r *runner, a *args) {
		what, word := a.next(), a.next()
		since := word == "since"
		if since {
			word = a.next()
		}
		equal(r.history(what, saltimbanque.SinceNavigation(since)), matcher(word))
	},
	"soon-history": func(r *runner, a *args) {
		what, want := a.next(), matcher(a.next())
		r.soonEqual(want, func() any { return r.history(what, saltimbanque.SinceNavigation(false)) })
	},
	"clear-history": func(r *runner, _ *args) { r.page.ClearHistory() },
	"opener": func(r *runner, a *args) {
		equal(r.page.Opener() != nil, parseJSON(a.next()))
	},
}

func (r *runner) history(what string, since saltimbanque.HistoryOption) []string {
	texts := []string{}
	switch what {
	case "console":
		all, err := r.page.ConsoleMessages(since)
		check(err)
		for _, m := range all {
			texts = append(texts, m.Text)
		}
	case "requests":
		all, err := r.page.Requests()
		check(err)
		for _, q := range all {
			r.saw(q)
		}
		return []string{strconv.Itoa(len(all)), r.path(all[0].URL()), r.path(all[len(all)-1].URL())}
	case "errors":
		all, err := r.page.PageErrors(since)
		check(err)
		for _, e := range all {
			texts = append(texts, e.Message)
		}
	default:
		failf("no history of %q", what)
	}
	return texts
}

// listen page|context|new EVENT...
//
// The events of a page go into the list as "console log hello", those of a context as
// "first console log hello" or "other ...", by the page that they are from, and those of
// a page that opens later, as "new ...". A service worker is "worker ...".
func (r *runner) listen(a *args) {
	who := a.next()
	var names []string
	for !a.empty() {
		names = append(names, a.next())
	}
	first := r.tabs[0]
	add := func(l *saltimbanque.Listener) { r.listeners = append(r.listeners, l) }
	switch who {
	case "page":
		for _, name := range names {
			add(r.listenTo(eventsOf(r.page), name, func(*saltimbanque.Page) string { return "" }))
		}
	case "context":
		for _, name := range names {
			add(r.listenTo(eventsOfContext(r.context), name, func(p *saltimbanque.Page) string {
				switch p {
				case nil:
					return "worker "
				case first:
					return "first "
				}
				return "other "
			}))
		}
	case "new":
		add(r.context.OnPage(func(p *saltimbanque.Page) {
			r.record(&r.events, "new page")
			for _, name := range names {
				r.listenTo(eventsOf(p), name, func(*saltimbanque.Page) string { return "new " })
			}
		}))
	default:
		failf("cannot listen to %q", who)
	}
}

type (
	listener       = saltimbanque.Listener
	event[E any]   = func(func(E)) *listener
	eventFunctions struct {
		page, close, crash, load, dom event[*saltimbanque.Page]
		console                       event[saltimbanque.ConsoleMessage]
		pageError                     event[saltimbanque.PageError]
		dialog                        func(func(*saltimbanque.Dialog) error) *listener
		dialogClosed                  event[*saltimbanque.Dialog]
		download                      event[*saltimbanque.Download]
		request, finished, failed     event[*saltimbanque.Request]
		response                      event[*saltimbanque.Response]

		frameAttached, frameNavigated, frameDetached event[*saltimbanque.Frame]
	}
)

func eventsOf(p *saltimbanque.Page) eventFunctions {
	return eventFunctions{
		page: p.OnPopup, close: p.OnClose, crash: p.OnCrash, load: p.OnLoad, dom: p.OnDOMContentLoaded,
		console: p.OnConsole, pageError: p.OnPageError, dialog: p.OnDialog, dialogClosed: p.OnDialogClosed, download: p.OnDownload,
		request: p.OnRequest, response: p.OnResponse, finished: p.OnRequestFinished, failed: p.OnRequestFailed,
		frameAttached: p.OnFrameAttached, frameNavigated: p.OnFrameNavigated, frameDetached: p.OnFrameDetached,
	}
}

func eventsOfContext(c *saltimbanque.BrowserContext) eventFunctions {
	return eventFunctions{
		page: c.OnPage, close: c.OnPageClose, load: c.OnPageLoad,
		console: c.OnConsole, pageError: c.OnPageError, dialog: c.OnDialog, dialogClosed: c.OnDialogClosed, download: c.OnDownload,
		request: c.OnRequest, response: c.OnResponse, finished: c.OnRequestFinished, failed: c.OnRequestFailed,
		frameAttached: c.OnFrameAttached, frameNavigated: c.OnFrameNavigated, frameDetached: c.OnFrameDetached,
	}
}

// listenTo adds a word of events to the list, with whose page it is.
func (r *runner) listenTo(e eventFunctions, name string, whose func(*saltimbanque.Page) string) *listener {
	on := eventWords[name]
	if on == nil {
		failf("unknown event %q", name)
	}
	return on(r, e, func(p *saltimbanque.Page, details ...string) {
		r.record(&r.events, whose(p)+strings.Join(append([]string{name}, details...), " "))
	})
}

// say writes an event of a page, with details, into the list.
type say = func(p *saltimbanque.Page, details ...string)

func plain(say say) func(*saltimbanque.Page) {
	return func(p *saltimbanque.Page) { say(p) }
}

var events = map[string]func(*runner, eventFunctions, say) *listener{
	"page":  func(_ *runner, e eventFunctions, say say) *listener { return e.page(plain(say)) },
	"close": func(_ *runner, e eventFunctions, say say) *listener { return e.close(plain(say)) },
	"crash": func(_ *runner, e eventFunctions, say say) *listener { return e.crash(plain(say)) },
	"load":  func(_ *runner, e eventFunctions, say say) *listener { return e.load(plain(say)) },
	"dom":   func(_ *runner, e eventFunctions, say say) *listener { return e.dom(plain(say)) },
	"console": func(_ *runner, e eventFunctions, say say) *listener {
		return e.console(func(m saltimbanque.ConsoleMessage) { say(m.Page, m.Type, m.Text) })
	},
	"console-at": func(r *runner, e eventFunctions, say say) *listener {
		return e.console(func(m saltimbanque.ConsoleMessage) { say(m.Page, r.place(m.URL, m.Line, m.Column)) })
	},
	"error": func(_ *runner, e eventFunctions, say say) *listener {
		return e.pageError(func(x saltimbanque.PageError) { say(x.Page, "["+x.Name+"]", x.Message) })
	},
	"error-at": func(r *runner, e eventFunctions, say say) *listener {
		return e.pageError(func(x saltimbanque.PageError) { say(x.Page, r.place(x.URL, x.Line, x.Column)) })
	},
	"stack": func(_ *runner, e eventFunctions, say say) *listener {
		return e.pageError(func(x saltimbanque.PageError) { say(x.Page, x.Stack) })
	},
	"dialog": func(_ *runner, e eventFunctions, say say) *listener {
		return e.dialog(func(d *saltimbanque.Dialog) error {
			say(d.Page(), d.Type(), d.Message())
			return d.Dismiss()
		})
	},
	"dialogclosed": func(_ *runner, e eventFunctions, say say) *listener {
		return e.dialogClosed(func(d *saltimbanque.Dialog) { say(d.Page(), d.Type(), d.Message()) })
	},
	"request": func(r *runner, e eventFunctions, say say) *listener {
		return e.request(func(q *saltimbanque.Request) { r.saw(q); say(q.Page(), q.Method(), r.path(q.URL())) })
	},
	"response": func(r *runner, e eventFunctions, say say) *listener {
		return e.response(func(s *saltimbanque.Response) {
			r.saw(s.Request())
			say(s.Request().Page(), strconv.Itoa(s.Status()), r.path(s.URL()))
		})
	},
	"finished": func(r *runner, e eventFunctions, say say) *listener {
		return e.finished(func(q *saltimbanque.Request) { r.saw(q); say(q.Page(), r.path(q.URL())) })
	},
	"failed": func(r *runner, e eventFunctions, say say) *listener {
		return e.failed(func(q *saltimbanque.Request) { r.saw(q); say(q.Page(), r.path(q.URL()), q.Failure()) })
	},
	"download": func(_ *runner, e eventFunctions, say say) *listener {
		return e.download(func(d *saltimbanque.Download) { say(d.Page(), d.SuggestedName()) })
	},
}

// place writes where a script is, without the address of the server.
func (r *runner) place(url string, line, column int) string {
	return fmt.Sprintf("%s:%d:%d", cmp.Or(strings.TrimPrefix(url, r.server.Prefix), "-"), line, column)
}
