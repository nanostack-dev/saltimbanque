// Package driver is the line between saltimbanque and a browser. What is above it
// (locators, waiting, checks, redaction) is written once. What is below it is written
// once for each browser. It holds only what somebody uses today.
//
// A method with a context waits for the browser. The others never wait, so they may be
// called while a lock is held and by the receiver of events. Their done functions run
// there too, in order with the events around the answer.
package driver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os/exec"
	"time"
)

// Errors of a driver. Everything else that it returns is final.
var (
	ErrWorldEnded = errors.New("the document changed")
	ErrFrameGone  = errors.New("the frame is gone")
	ErrNoNode     = errors.New("the element is not in the document")
	ErrNoLayout   = errors.New("the element is not rendered")
	ErrNotRouted  = errors.New("the browser does not route the pointer to the iframe yet")
	ErrDownload   = errors.New("the address is a download")
	ErrClosed     = errors.New("the browser is gone")
	ErrCrashed    = errors.New("the renderer process ended")
	ErrTooLarge   = errors.New("the content is larger than what the browser keeps")
	ErrForgotten  = errors.New("the browser has forgotten the content")
)

// ScriptError is an exception of the page. The script ran, so do not run it again.
type ScriptError struct{ Message string }

func (e *ScriptError) Error() string { return e.Message }

// Refused is the answer of a browser that did not do what it was asked.
type Refused struct{ Text string }

func (e *Refused) Error() string { return e.Text }

// SettingError says which of the Settings is wrong.
type SettingError struct{ Reason string }

func (e *SettingError) Error() string { return e.Reason }

// LoadError says why an address was not opened.
type LoadError struct {
	Reason   string
	Canceled bool // the old document stays; otherwise an error page takes its place
}

func (e *LoadError) Error() string { return e.Reason }

// SentError is a failure after a press was on its way. The page may have handled it, so do
// not repeat it.
type SentError struct{ Err error }

func (e *SentError) Error() string { return e.Err.Error() }
func (e *SentError) Unwrap() error { return e.Err }

type (
	ContextID    string
	PageID       string
	FrameID      string
	NavigationID string // of one document; empty for a change inside the document
	RequestID    string
	DialogID     string
	DownloadID   string
)

// Kind is a kind of browser. drivers.go has one line for each.
type Kind interface {
	// Find returns the installed program. With headed, it can show a window.
	Find(headed bool) (path string, err error)

	// Command returns the arguments that start it. It reads commands from descriptor 3 and
	// writes messages to descriptor 4. An error tells which option is wrong, so that none is
	// ignored.
	Command(o LaunchOptions) ([]string, error)

	// Open speaks to a browser that has started. From then on the sink gets its events. The
	// last one is BrowserGone, also when Open fails.
	Open(ctx context.Context, c Connection) (Browser, error)
}

// Connection leads to a running browser.
type Connection struct {
	Messages io.Reader // of the browser
	Commands io.WriteCloser
	Headed   bool
	Script   string       // runs in the utility world of each document, before the page
	Tell     string       // name of a function that only Script finds. It sends its one argument, a text, as BindingCalled
	Logger   *slog.Logger // gets the messages, without what can be secret; may be nil
	Sink     Sink
}

// Browser is a running browser.
type Browser interface {
	Version() string // without a name

	// NewContext makes a context whose settings hold for each page of it before its first
	// request, popups included. It refuses downloads.
	NewContext(ctx context.Context, s Settings) (Context, error)

	// Close asks the browser to end. BrowserGone follows.
	Close()
}

// LaunchOptions are the options of Launch that become arguments.
type LaunchOptions struct {
	Profile string // directory of the browser
	Headed  bool
	Proxy   string   // our local proxy: nothing may go around it, loopback included
	Args    []string // more arguments
	Drop    []string // names of default arguments to leave out
	Sandbox bool
}

// MaxPixels is the area of the largest page and of the largest picture. The answer with a
// picture must fit into one message of the browser.
const MaxPixels = 25_000_000

// Settings hold for each page of a context, before its first request. An empty field leaves
// what the browser does by itself.
type Settings struct {
	Width, Height     int // of a page; a popup can ask for another size
	UserAgent         string
	Locale, Timezone  string
	ColorScheme       string // light or dark
	Headers           map[string]string
	IgnoreHTTPSErrors bool
}

// Watch says what somebody wants to know. A driver drops the rest unread.
type Watch struct {
	Console  bool // Console and Exception
	Requests bool // those that ask for no document

	// Bodies is how many bytes of responses each renderer keeps for Content. It holds for
	// answers that start later, and with 0 the renderers forget what they have.
	Bodies int64

	// Intercept makes each request wait for its Route.
	Intercept bool
}

// Timing holds the moments of a request since Start, -1 for one that did not happen or that
// nobody knows.
type Timing struct {
	Start                              time.Time
	DNSStart, DNSEnd                   time.Duration
	ConnectStart, TLSStart, ConnectEnd time.Duration
	RequestStart, ResponseStart        time.Duration
}

// TLS describes the certificate of a server.
type TLS struct {
	Protocol, Subject, Issuer string
	ValidFrom, ValidTo        time.Time
}

// InitScript runs beside the scripts of the page in each new document, before them.
type InitScript struct {
	// Number is that of no other script of the browser. Scripts run in the order of their
	// numbers, so one that is added later has a larger number.
	Number int
	Source string

	// Binding, when set, is a function of window that the script finds. It sends its one
	// argument, a text, as BindingCalled. Several scripts can name the same one.
	Binding string

	Now bool // run it in the documents that are there too
}

// Content is the body of a response that has ended.
type Content interface {
	// Read asks for it now. done gets ErrTooLarge or ErrForgotten when the browser has it no
	// more.
	Read(done func([]byte, error))
}

// Route decides about a request that waits. Only the first call counts. done, which can be
// nil, gets the error of the browser: nil too when the page has given up the request.
type Route interface {
	Continue(c Changes, done func(error))
	Fulfill(r Reply, done func(error))

	// Abort fails the request. reason is a name such as "failed" or "timedout"; one that is
	// unknown is an error at once.
	Abort(reason string, done func(error)) error
}

// Changes replace parts of a request; an empty field changes nothing. They hold for its
// redirects too.
type Changes struct {
	URL, Method string
	Headers     []Header
	Body        []byte
}

// Reply is an answer in place of the one of the server.
type Reply struct {
	Status  int
	Headers []Header
	Body    []byte
}

type Header struct{ Name, Value string }

// Context is one set of cookies and storage.
type Context interface {
	ID() ContextID

	// NewPage opens a page. PageOpened came before it returns, and PageReady follows. With
	// hidden, each request of the page gets an empty document and reaches no server. When ctx
	// ends first, the page is closed again.
	NewPage(ctx context.Context, hidden bool) (PageID, error)

	// Close closes the context with its pages. A PageClosed for each of them can come later.
	Close(ctx context.Context) error

	Cookies(ctx context.Context) ([]Cookie, error)
	SetCookies(ctx context.Context, list []Cookie) error
	ClearCookies(ctx context.Context) error

	// SetDownloads lets the browser write downloads to a directory. An empty one refuses
	// them all. At DownloadProgress with Done, the name of the file is the id. The driver
	// removes every other file: of a download that was cancelled, or that nobody was told of.
	SetDownloads(dir string, done func())

	// SetWatch asks for the requests of service workers, which belong to no page, and for
	// their bodies. The other fields of w do not count. done runs when the browser hears
	// the workers that run now, so that what a later command causes is not missed.
	SetWatch(w Watch, done func())

	// SetScripts replaces the scripts of all pages, also of those that open later. done,
	// which can be nil, runs when all processes have them.
	SetScripts(list []InitScript, done func())

	// CancelDownload ends a download, and removes its file even if it is complete.
	CancelDownload(id DownloadID)
}

// Cookie is a cookie of the browser. Expires is in Unix seconds: -1 for one that ends with
// the session, and 0 removes it. SameSite is empty when the server did not say.
type Cookie struct {
	Name, Value, Domain, Path, SameSite string
	Expires                             float64
	HTTPOnly, Secure                    bool

	// PartitionKey is the site of the page that a partitioned cookie belongs to.
	// CrossSiteAncestor says that a frame of another site was above.
	PartitionKey      string
	CrossSiteAncestor bool
}

// Page is what a tab can do.
type Page interface {
	Navigator
	Nodes
	Input
	Camera

	// SetWatch changes what the page tells. done, which can be nil, runs when it holds in all
	// processes of the page. A worker can be busy for ever, so done does not wait for one.
	SetWatch(w Watch, done func())

	// SetScripts replaces the scripts of this page, which it has beside those of its context.
	SetScripts(list []InitScript, done func())

	// Close returns when PageClosed was delivered. The page cannot refuse.
	Close(ctx context.Context) error

	// Discard closes the page and does not wait. A page that is discarded while its
	// PageOpened is delivered was never prepared.
	Discard()
}

// Navigator opens documents. The end of a navigation comes as an event.
type Navigator interface {
	// Navigate returns when the browser has accepted the address. It fails with a
	// *LoadError, and the id of the navigation, when the address cannot be opened, and
	// with ErrDownload when it is a file.
	Navigate(ctx context.Context, f FrameID, url, referer string) (NavigationID, error)
	Reload(ctx context.Context) error

	// History goes back or forward. It reports false when there is no such entry.
	History(ctx context.Context, delta int) (bool, error)

	// Settle returns when every event that earlier input has caused was delivered. A
	// navigation that input started is known then.
	Settle(ctx context.Context) error

	// AnswerDialog closes a dialog; text is for a prompt.
	AnswerDialog(id DialogID, accept bool, text string)
}

// WorldKind is where a script runs.
type WorldKind int

const (
	Main    WorldKind = iota // beside the scripts of the page
	Utility                  // the same document, with globals of its own
)

// World is one kind of world in one document. All calls fail with ErrWorldEnded when the
// document is gone.
type World interface {
	Kind() WorldKind

	// Call runs a script and waits for its promise.
	Call(ctx context.Context, c Call) (Value, error)

	// Post starts a script. It is in order only with other calls to the same World. Input
	// takes another way and can overtake it: what input depends on, such as the guard of
	// a click, goes through Call, and the input is sent after its answer.
	Post(c Call)

	// Release forgets objects.
	Release(objects ...Object)
}

// Call is a script. With World.Call the page takes it for an act of the user.
type Call struct {
	Source   string  // an expression, or the source of a function
	Function bool    // call it with This and Args
	This     *Object // nil is the global object
	Args     []Value
	Keep     bool // answer with an Object, unless the result is a plain value
}

// Value goes into a script or comes out of it. The zero value is undefined.
type Value struct {
	JSON   json.RawMessage
	Number string // NaN, Infinity or -Infinity, which JSON does not have
	Object *Object
}

// Object is a value that lives in a world until it is released.
type Object struct {
	World World
	Ref   string // means something to the driver only
}

// Nodes answers what scripts cannot find out.
type Nodes interface {
	// ContentFrame returns the frame of an iframe element, or an empty text.
	ContentFrame(ctx context.Context, element Object) (FrameID, error)

	// FrameElement returns the iframe element of a frame. in is a world of its document.
	FrameElement(ctx context.Context, f FrameID, in World) (Object, error)

	// Adopt returns the same node in another world of the document.
	Adopt(ctx context.Context, node Object, to World) (Object, error)

	// Box counts from the corner of the nearest frame with OwnViewport, see FrameMoved: that
	// of the node or one around it. It fails with ErrNoLayout for an element that is not
	// rendered.
	Box(ctx context.Context, node Object) (Box, error)

	// ScrollIntoView scrolls everything around the node, if it is out of view.
	ScrollIntoView(ctx context.Context, node Object) error

	// SetFiles gives files of this machine to a file input, which fires its events.
	SetFiles(ctx context.Context, input Object, paths []string) error

	// Listens reports whether the scripts of the page listen to one of the events on this
	// node, which is of their world, or on one around it: slot, parent, shadow host. The
	// body and what is above it do not count. While the answer is no, an action waits a
	// moment longer, for scripts that start late.
	Listens(ctx context.Context, node Object, events []string) (bool, error)

	// Properties returns the own properties of an object that hold an object.
	Properties(ctx context.Context, o Object) ([]Property, error)

	// ClosedRoots returns the shadow roots that scripts cannot reach. A world whose
	// document could not be searched has no entry.
	ClosedRoots(ctx context.Context, worlds []World) map[World][]Object
}

type Property struct {
	Name  string
	Value Object
}

type Point struct{ X, Y float64 }

// Quad is a box after transforms: top left, top right, bottom right, bottom left.
type Quad [4]Point

// Box holds two of the CSS boxes of an element.
type Box struct{ Content, Border Quad }

// Input sends events of the user. The state of the hands is kept above: each event says
// what is pressed after it. One caller at a time may use it.
type Input interface {
	// Dispatch sends the events in one go, so that the page has no idle moment between
	// them, and returns when the page has handled all.
	//
	// target is the frame that the pointer goes to, or empty. When the pointer does not
	// reach it, nothing was pressed and the error is ErrNotRouted. An error after a press
	// is a *SentError.
	//
	// A move that comes alone, with the left button down, starts a native drag if the page
	// wants one. Such a drag follows the moves that come alone, and a release that comes
	// alone drops it.
	Dispatch(ctx context.Context, target FrameID, events ...InputEvent) error

	// Dragging reports whether a native drag is under way.
	Dragging() bool

	// LetGo ends a native drag without a drop and sends the events.
	LetGo(events ...InputEvent)
}

// InputEvent is one event with the state of the hands after it.
type InputEvent struct {
	Kind           InputKind
	At             Point // in the viewport of the main frame
	Modifiers      Modifiers
	Buttons        Buttons
	Button         Buttons // the one that this event presses or releases
	Clicks         int     // 2 for the second press of a double click
	DeltaX, DeltaY float64 // of Wheel
	Key            Key     // of KeyDown and KeyUp
	Text           string  // of InsertText
}

type InputKind int

const (
	MouseMove InputKind = iota
	MouseDown
	MouseUp
	Wheel
	KeyDown
	KeyUp
	InsertText // as a paste does, without key events
)

// Modifiers is a set of keys that are down.
type Modifiers int

const (
	Alt Modifiers = 1 << iota
	Control
	Meta
	Shift
)

// Buttons is a set of mouse buttons that are down.
type Buttons int

const (
	Left Buttons = 1 << iota
	Right
	Middle
)

// Key is a key of the American layout, as the pressed modifiers change it.
type Key struct {
	Name, Code  string
	Text        string // that it types
	WindowsCode int
	Location    int // 1 left, 2 right, 3 number pad
}

// Camera takes pictures.
type Camera interface {
	Screenshot(ctx context.Context, s Shot) ([]byte, error)
}

// Shot is a part of the main frame, in CSS pixels from the corner of its viewport.
type Shot struct {
	Region       Rect
	BeyondWindow bool   // the region reaches out of the viewport
	Format       string // png or jpeg
	Quality      int    // of jpeg, 1 to 100
}

type Rect struct{ X, Y, Width, Height float64 }

// PathError says that a path that somebody gave is not a program.
type PathError struct {
	Source string
	Err    error
}

func (e *PathError) Error() string { return e.Source + " does not name a program: " + e.Err.Error() }
func (e *PathError) Unwrap() error { return e.Err }

// Program checks a path that somebody gave. source names who did.
func Program(source, path string) (string, error) {
	found, err := exec.LookPath(path)
	if err != nil {
		return "", &PathError{source, err}
	}
	return found, nil
}
