package driver

import "time"

// Sink receives what a browser says about one page, or about itself when page is empty.
// Events that belong together come in one call, so that nobody sees half of a change. The
// calls come one after the other, in the order of the browser. A sink never blocks, and it
// calls only those methods of a driver that have no context.
type Sink func(page PageID, events ...Event)

// Event is something that a browser says.
//
// A frame has at most one document that it shows and one that it waits for. For the second
// come NavigationRequested, if a script or a link asks for it, RequestStarted, if it needs
// the network, and Navigated, or RequestEnded with a failure and no Navigated, or only
// NavigationDropped.
type Event interface{ event() }

type (
	// BrowserGone comes without a page, when every call has failed.
	BrowserGone struct{}

	// PageOpened announces a page, before anything else is said about it. The settings that
	// Page.Apply gets now hold for its first request.
	PageOpened struct {
		Context ContextID
		Page    Page
		Frame   FrameID // the main frame
		Opener  PageID  // of a popup; that page can be gone
		Asked   Size    // that the page wants for its popup; zero without one
		Hidden  bool    // of NewPage
	}

	// PageReady means that the page can be used, or never will be. Err is a *SettingError
	// when one of the Settings is wrong.
	PageReady struct{ Err error }

	// PageCrashed is the end of every call of the page. The tab is still there. Reason is
	// empty when the renderer has ended by itself.
	PageCrashed struct{ Reason string }

	// PageClosed means that the tab is gone.
	PageClosed struct{}

	// FrameAttached adds a frame. Without a parent it is the main frame, which only gets a
	// new id: a page that was loaded ahead has taken its place.
	FrameAttached struct {
		Frame, Parent FrameID
		OwnViewport   bool // see FrameMoved
	}

	// FrameMoved means that the frame goes on in another process. OwnViewport tells whether
	// Box counts from this frame, for it and for the frames below it.
	FrameMoved struct {
		Frame       FrameID
		OwnViewport bool
	}

	// FrameDetached removes a frame and all frames below it, with their worlds.
	FrameDetached struct{ Frame FrameID }

	// NavigationRequested means that the page asks for a new document in a frame.
	NavigationRequested struct{ Frame FrameID }

	// NavigationDropped means that nothing came of a NavigationRequested. It says nothing
	// about a document whose RequestStarted was there. Why is empty when nobody knows.
	NavigationDropped struct {
		Frame FrameID
		Why   string
	}

	// Navigated means that a frame shows a new document, or has a new address in the same
	// document. The frames of the old document were detached before.
	Navigated struct {
		Frame        FrameID
		ID           NavigationID // empty with SameDocument
		URL, Name    string
		SameDocument bool
	}

	// DocumentParsed means that a frame has all elements of its document. With Loaded, the
	// images, styles and iframes are there too.
	DocumentParsed struct {
		Frame  FrameID
		Loaded bool
	}

	// WorldCreated brings a world of a frame, in place of one of the same kind.
	WorldCreated struct {
		Frame FrameID
		World World
	}

	// WorldEnded comes before the driver ends the calls that still wait for the world, so
	// that a new look finds the next one.
	WorldEnded struct {
		Frame FrameID
		World World
	}

	// WorkerStarted brings a worker of a page before its script runs or, with Context, a
	// service worker, which has no page. Earlier means that one ran before anybody asked.
	WorkerStarted struct {
		Worker  WorkerID
		Context ContextID
		URL     string
		Earlier bool
	}

	// WorkerReady means that the script of a worker has run, so that World can be called. A
	// service worker that starts again has a new one, and none in between.
	WorkerReady struct {
		Worker WorkerID
		World  World
	}

	// WorkerEnded comes before the end of the calls that still wait for its world.
	WorkerEnded struct{ Worker WorkerID }

	// RequestStarted is a request, or its next step after a redirect. One for a document
	// always comes, the others while somebody watches, see Watch. After it come ResponseStarted,
	// if the server answers, HeadersKnown and RequestEnded, the last two in any order.
	RequestStarted struct {
		ID         RequestID
		Navigation NavigationID // of the document that it asks for
		Frame      FrameID      // that asked, or of that document; empty when nobody knows it any more
		Context    ContextID    // of a service worker, which has no page
		Worker     WorkerID     // with Context

		URL, Method    string
		Type           string            // document, script, fetch, ...
		Headers        map[string]string // that the page knows; several values have a line each
		Body           []byte            // nil also for a file, and for one that is too long
		HasBody        bool
		Start          time.Time
		RedirectedFrom RequestID
		Route          Route // nil without Watch.Intercept
	}

	// ResponseStarted is the answer of a server, a cache or a service worker.
	ResponseStarted struct {
		ID                RequestID
		URL               string
		Status            int
		StatusText        string
		Headers           map[string]string // that scripts can see
		Protocol          string            // http/1.1, h2, ...
		RemoteAddr        string            // host and port; empty from a cache
		TLS               *TLS
		FromServiceWorker bool
		Timing            Timing
		Content           Content // nil when nobody asked to keep it, see Watch
	}

	// HeadersKnown brings the headers that went over the network, cookies included. nil means
	// the ones that are known already. It comes once for each request, but not before its
	// answer. ResponseSize counts the bytes of the headers of the answer, or is 0.
	HeadersKnown struct {
		ID                RequestID
		Request, Response map[string]string
		ResponseSize      int64
	}

	// RequestEnded means that the last byte has arrived, or why it never will. After the
	// failure of a document that was not Canceled, the browser shows an error page some time
	// later: a Navigated with the same id.
	RequestEnded struct {
		ID         RequestID
		Navigation NavigationID // empty for a redirect: the document is still to come
		Failure    string       // empty when the server has answered
		Canceled   bool
		Redirected bool          // the next RequestStarted has this ID as RedirectedFrom
		At         time.Duration // since Timing.Start
		Size       int64         // of the answer on the network with its headers; -1 when unknown
	}

	// SocketOpened is a WebSocket that a page or one of its workers opens. This event and the
	// next ones come while somebody watches, see Watch, and in the order in which they stand
	// here. Each socket ends with SocketClosed.
	SocketOpened struct {
		ID  SocketID
		URL string
	}

	// SocketAsked is the request for the connection.
	SocketAsked struct {
		ID      SocketID
		Headers map[string]string
		Start   time.Time
	}

	// SocketAnswered is the answer of the server, with status 101 when it agrees.
	SocketAnswered struct {
		ID         SocketID
		Status     int
		StatusText string
		Headers    map[string]string
	}

	SocketMessage struct {
		ID     SocketID
		Sent   bool // by the page
		Binary bool
		Data   []byte
		At     time.Time
		Lost   bool // the message was too long to keep
	}

	SocketFailed struct {
		ID     SocketID
		Reason string
	}

	SocketClosed struct{ ID SocketID }

	// Console is a message of a script, or of the browser about the page. It comes only
	// while somebody watches, see Watch. One of a service worker comes without a page.
	Console struct {
		Frame  FrameID // of the script; empty in a worker
		Worker WorkerID
		World  World   // of Args; without it nobody can read them
		Args   []Value // that the script has written
		// Release lets the browser forget the objects of Args. It is nil without any.
		Release func()

		Type, Text   string
		URL          string
		Line, Column int
		Time         time.Time
		Lost         bool // the message was too long to keep
	}

	// Exception is one that no script has caught. It comes under the same condition.
	Exception struct {
		Name, Message string // of an Error; else Message is what was thrown
		Stack         string
		URL           string
		Line, Column  int
		Lost          bool
	}

	// BindingCalled is a call of the function that an InitScript names, or that Connection
	// names when World is the utility world. WorldEnded comes after the calls of a document.
	BindingCalled struct {
		Frame FrameID
		World World
		Text  string
	}

	// DialogOpened asks for AnswerDialog: until then no script of the page runs.
	DialogOpened struct {
		ID      DialogID
		Type    string // alert, confirm, prompt or beforeunload
		Text    string
		Default string // of a prompt
	}

	// DialogClosed comes after an answer, and when the dialog goes away by itself.
	DialogClosed struct{ ID DialogID }

	// FilmFrame is a picture of SetFilm. Size is that of the page, in CSS pixels. No other one
	// comes before Next, which can be called at any time.
	FilmFrame struct {
		JPEG  []byte
		Size  Size
		Drawn time.Time // on the screen
		Next  func()
	}

	// FileChooserOpened comes when a file input asks for files. Input is of World, which is
	// the Utility one.
	FileChooserOpened struct {
		Frame    FrameID
		World    World
		Input    Object
		Multiple bool
	}

	// DownloadStarted also comes for a download that is refused. Name is what the server or
	// the page suggests.
	DownloadStarted struct {
		ID        DownloadID
		URL, Name string
	}

	// DownloadProgress comes without a page. Size is that of the whole file, or what has
	// arrived when nobody knows it.
	DownloadProgress struct {
		ID             DownloadID
		Size           int64
		Done, Canceled bool
	}
)

func (BrowserGone) event()         {}
func (PageOpened) event()          {}
func (PageReady) event()           {}
func (PageCrashed) event()         {}
func (PageClosed) event()          {}
func (FrameAttached) event()       {}
func (FrameMoved) event()          {}
func (FrameDetached) event()       {}
func (NavigationRequested) event() {}
func (NavigationDropped) event()   {}
func (Navigated) event()           {}
func (DocumentParsed) event()      {}
func (WorldCreated) event()        {}
func (WorldEnded) event()          {}
func (WorkerStarted) event()       {}
func (WorkerReady) event()         {}
func (WorkerEnded) event()         {}
func (RequestStarted) event()      {}
func (ResponseStarted) event()     {}
func (HeadersKnown) event()        {}
func (RequestEnded) event()        {}
func (SocketOpened) event()        {}
func (SocketAsked) event()         {}
func (SocketAnswered) event()      {}
func (SocketMessage) event()       {}
func (SocketFailed) event()        {}
func (SocketClosed) event()        {}
func (Console) event()             {}
func (Exception) event()           {}
func (BindingCalled) event()       {}
func (DialogOpened) event()        {}
func (DialogClosed) event()        {}
func (FilmFrame) event()           {}
func (FileChooserOpened) event()   {}
func (DownloadStarted) event()     {}
func (DownloadProgress) event()    {}
