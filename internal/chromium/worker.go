package chromium

import (
	"encoding/json"

	"github.com/nanostack-dev/saltimbanque/internal/chromium/cdp"
	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// workerScript is what runs in a worker of a page, or in a service worker. The lock of its
// source guards it.
type workerScript struct {
	id      driver.WorkerID
	session *cdp.Session
	large   *largeScripts
	handles *consoleHandles
	tell    func(driver.Event)
	end     func(*World) // makes its calls fail, once the engine knows

	world  *World // nil without a context
	loaded bool   // the script has run to its end
	hears  bool   // the browser has told what came before we listened
}

// listen asks for the context of the script. The browser repeats the old messages of a worker
// that runs already before it answers.
func (w *workerScript) listen(change func(func())) {
	w.session.Send("Runtime.enable", nil, func(json.RawMessage, error) {
		change(func() { w.hears = true })
	})
}

// onEvent follows the script. A service worker that starts again has a new context.
func (w *workerScript) onEvent(method string, raw json.RawMessage) {
	switch method {
	case "Inspector.workerScriptLoaded":
		w.loaded = true
		w.ready()
	case "Inspector.targetCrashed": // or stopped
		w.loaded = false
		w.drop()
	case "Runtime.executionContextDestroyed", "Runtime.executionContextsCleared":
		w.drop()
	case "Runtime.executionContextCreated":
		c := decode[struct {
			Context contextPayload `json:"context"`
		}](raw).Context
		w.drop()
		w.world = &World{session: w.session, kind: driver.Main, id: c.ID, unique: c.UniqueID, ended: make(chan struct{}), large: w.large}
		w.ready()
	}
}

func (w *workerScript) ready() {
	if w.loaded && w.world != nil {
		w.tell(driver.WorkerReady{Worker: w.id, World: w.world})
	}
}

// drop ends the world, if there is one.
func (w *workerScript) drop() {
	if w.world != nil {
		w.tell(driver.WorkerReady{Worker: w.id})
		w.end(w.world)
		w.world = nil
	}
}

// gone ends the worker.
func (w *workerScript) gone() {
	w.tell(driver.WorkerEnded{Worker: w.id})
	if w.world != nil {
		w.end(w.world)
	}
}
