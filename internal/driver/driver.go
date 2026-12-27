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
	ErrDetached   = errors.New("the session has ended")
	ErrShared     = errors.New("the frame has no process of its own")
)

// Move is where History leads.
type Move struct {
	Found        bool   // or there is no such entry, and nothing happens
	URL          string // of the page then
	MaybeInFrame bool   // perhaps only an iframe changes
}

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
	WorkerID     string
)

// Kind is a kind of browser. drivers.go has one line for each.
type Kind interface {
	// Find returns the installed program. With headed, it can show a window. channel names one
	// of several that can be installed; empty is the best one.
	Find(headed bool, channel string) (path string, err error)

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
	Profile  bool         // what is in it counts: DefaultContext comes next, and no event before
	Script   string       // runs in the utility world of each document, before the page
	Tell     string       // name of a function that only Script finds. It sends its one argument, a text, as BindingCalled
	Logger   *slog.Logger // gets the messages, without what can be secret; may be nil
	Sink     Sink
	Files    Files // where SetDownloads puts them

	// Shared means that the browser belongs to somebody else. Close ends only what was made
	// through this connection.
	Shared bool
}

// Files is a file system that the browser writes to.
type Files interface {
	List(dir string) (names []string, err error)
	Remove(path string) error
}

// Browser is a running browser.
type Browser interface {
	Version() string   // without a name
	UserAgent() string // of its pages, unless Settings has another

	// NewContext makes a context whose settings hold for each page of it before its first
	// request, popups included. It refuses downloads.
	NewContext(ctx context.Context, s Settings) (Context, error)

	// DefaultContext makes the context of the profile, with Connection.Profile. known gets it
	// before any event of it. It ends with the browser.
	DefaultContext(ctx context.Context, s Settings, known func(Context)) error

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

// Settings are the whole wanted state of a page, before its first request. An empty field
// leaves what the browser does by itself.
type Settings struct {
	Size, Screen Size    // in CSS pixels; without Size a page has that of its window
	Scale        float64 // pixels of the screen for one of CSS

	// Mobile reads the meta tag viewport, and hides scroll bars. Touch sends touch events.
	Mobile, Touch bool

	UserAgent        string
	Locale, Timezone string
	Media            Media
	Headers          map[string]string

	// Position is that of the device. Without it, the browser asks the machine.
	Position *Position

	Offline bool

	// These count only when the context is made. Without JavaScript, the scripts of pages do
	// not run, and a World calls functions as before, but its timers never fire.
	IgnoreHTTPSErrors, BypassCSP, NoJavaScript bool

	// Untouched leaves Media and downloads as they are, in a context that somebody else uses.
	Untouched bool

	Proxy string // our local proxy, if the context has one of its own: nothing may go around it
}

// Permissions are the names of the web that Grant can know. A browser may know fewer.
var Permissions = []string{
	"accelerometer", "ambient-light-sensor", "background-sync", "camera", "clipboard-read", "clipboard-write",
	"geolocation", "gyroscope", "local-fonts", "local-network-access", "magnetometer", "microphone", "midi",
	"midi-sysex", "notifications", "payment-handler", "screen-wake-lock", "storage-access",
}

// Position is a place on earth, with an accuracy in meters.
type Position struct {
	Latitude, Longitude, Accuracy float64

	Unavailable bool // the device does not know it
}

// Size is the size of a page or of a screen.
type Size struct{ Width, Height int }

// Media are the features that a style sheet asks for. An empty one is that of the machine.
type Media struct {
	Type          string // screen or print
	ColorScheme   string // light, dark or no-preference
	ReducedMotion string // reduce or no-preference
	ForcedColors  string // active or none
	Contrast      string // more or no-preference
}

// Watch says what somebody wants to know. A driver drops the rest unread.
type Watch struct {
	Console  bool // Console and Exception
	Requests bool // those that ask for no document
	Workers  bool // service workers, although nobody wants their messages or requests

	// Bodies is how many bytes of responses each renderer keeps for Content. It holds for
	// answers that start later, and with 0 the renderers forget what they have.
	Bodies int64

	// Sockets brings the events of WebSockets that open from then on. Their messages come
	// only with SocketMessages.
	Sockets, SocketMessages bool

	// Intercept makes each request wait for its Route.
	Intercept bool

	// Logins answer the servers that ask for a login, nil for nobody. The first one for an
	// origin counts, once for each request.
	Logins *[]Login

	// Choosers sends FileChooserOpened in place of a window of the system.
	Choosers bool
}

// SocketID names a WebSocket. It is unique in the browser.
type SocketID string

// Login is for an origin such as https://shop.test, or for all when Origin is empty.
type Login struct{ Origin, Username, Password string }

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

// Route decides about a request that waits. Only the first call counts, unless the browser
// refuses it. done, which can be nil, gets the error of the browser: nil too when the page has
// given up the request.
type Route interface {
	Continue(c Changes, done func(error))
	Fulfill(r Reply, done func(error))

	// Abort fails the request. reason is a name such as "failed" or "timedout"; one that is
	// unknown is an error at once.
	Abort(reason string, done func(error)) error
}

// Changes replace parts of a request; an empty field changes nothing. Headers that belong to
// the browser, such as Cookie, Host and Origin, keep their value. The others hold for its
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

	// Routed gives the request that a redirect causes a Route too.
	Routed bool
}

type Header struct{ Name, Value string }

// Context is one set of cookies and storage.
type Context interface {
	ID() ContextID

	// NewPage opens a page. PageOpened came before it returns, and PageReady follows. When ctx
	// ends first, the page is closed again.
	NewPage(ctx context.Context, p NewPage) (PageID, error)

	// Close closes the context with its pages. A PageClosed for each of them can come later.
	Close(ctx context.Context) error

	// Apply replaces the settings for the pages that open later, and for the service workers
	// that run and that start. done, which can be nil, runs when those that run have them.
	Apply(s Settings, done func())

	Cookies(ctx context.Context) ([]Cookie, error)
	SetCookies(ctx context.Context, list []Cookie) error
	ClearCookies(ctx context.Context) error

	// Grant replaces the permissions that pages of an origin have, or those of all origins
	// without one of their own if it is empty. Pages get no other permission then. The names
	// are those of the web. A name that the browser does not know is a SettingError at once,
	// and done does not run.
	Grant(origin string, names []string, done func(error)) error

	// ResetPermissions takes back what Grant did.
	ResetPermissions(done func(error))

	// SetDownloads lets the browser write downloads to a directory. An empty one refuses
	// them all, or leaves them to the user of a Shared browser. At DownloadProgress with Done,
	// the name of the file is the id. The driver removes every other file: of a download that
	// was cancelled, or that nobody was told of.
	SetDownloads(dir string, done func())

	// SetWatch asks for the requests of service workers, which belong to no page, for their
	// bodies and their routes. The other fields of w do not count. done runs when the browser
	// hears the workers that run now, so that what a later command causes is not missed.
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

// NewPage says how to open a page.
type NewPage struct {
	Hidden     bool // its requests get an empty document and reach no server
	Background bool // it does not come to the front of the window
}

// Page is what a tab can do.
type Page interface {
	Navigator
	Nodes
	Input
	Camera

	// Apply replaces the settings, also in the iframes and workers. done, which can be nil,
	// runs when all processes have them, with what the browser refused. It does not wait for a
	// worker, which can be busy for ever.
	Apply(s Settings, done func(error))

	// SetWatch changes what the page tells. done, which can be nil, runs when it holds in all
	// processes of the page. A worker can be busy for ever, so done does not wait for one.
	SetWatch(w Watch, done func())

	// SetScripts replaces the scripts of this page, which it has beside those of its context.
	SetScripts(list []InitScript, done func())

	// CollectGarbage frees what no script can reach, in all processes of the page.
	CollectGarbage(ctx context.Context) error

	// Activate brings the page to the front of its window.
	Activate(ctx context.Context) error

	// Close returns when PageClosed was delivered. The page cannot refuse.
	Close(ctx context.Context) error

	// AskToClose runs the beforeunload handlers of the page, and closes it unless they, or the
	// answer to their dialog, want to stay. It does not wait for that.
	AskToClose(ctx context.Context) error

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

	// History goes one entry back or forward: delta is -1 or 1. With notEmpty, the empty page that a
	// tab starts with is no entry.
	History(ctx context.Context, delta int, notEmpty bool) (Move, error)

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

	// Properties returns the properties that a loop over an object finds, without those that
	// it inherits and those that a function computes.
	Properties(ctx context.Context, o Object) ([]Property, error)

	// Release forgets objects.
	Release(objects ...Object)
}

// Call is a script. With World.Call the page takes it for an act of the user, unless Quiet.
type Call struct {
	Source   string  // an expression, or the source of a function
	Function bool    // call it with This and Args
	This     *Object // nil is the global object
	Args     []Value
	Keep     bool // answer with an Object, unless the result is a plain value
	Quiet    bool // it only looks, for somebody who watches
}

// Value goes into a script or comes out of it. The zero value is undefined.
type Value struct {
	JSON   json.RawMessage
	Number string // what JSON cannot tell: NaN, Infinity, -Infinity, and with JSON -0 and 12n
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

	// ClosedRoots returns the shadow roots that scripts cannot reach. A world whose
	// document could not be searched has no entry.
	ClosedRoots(ctx context.Context, worlds []World) map[World][]Object
}

type Property struct {
	Name  string
	Value Value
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

	// CancelDrag ends a native drag without a drop. It returns when the page knows.
	CancelDrag(ctx context.Context) error

	// LetGo does the same without waiting, and then sends the events.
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
	DeltaX, DeltaY float64 // of Wheel and TouchSwipe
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
	TouchTap   // a finger that comes down and goes up again, dispatched alone
	TouchSwipe // the same with a move between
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
	Location    int  // 1 left, 2 right, 3 number pad
	Repeat      bool // it was down before
}

// Camera takes pictures.
type Camera interface {
	Screenshot(ctx context.Context, s Shot) ([]byte, error)

	// SetFilm sends a FilmFrame when the page looks different, and one at the start. nil ends
	// it.
	SetFilm(f *Film)
}

// Film says how the pictures of SetFilm are. They keep the shape of the page inside Size.
type Film struct {
	Size    Size
	Quality int // of the JPEG, 1 to 100
}

// Printer is a Page whose browser makes PDF files.
type Printer interface {
	PDF(ctx context.Context, o PDF, to io.Writer) error
}

// PDF says how to print. All lengths are in inches.
type PDF struct {
	Paper                    PaperSize
	Top, Right, Bottom, Left float64 // margins
	Scale                    float64
	Landscape                bool
	Background               bool
	PreferCSS                bool // the size that the document asks for
	Tagged, Outline          bool
	Ranges                   string // such as 1-5,8; empty for all pages
	HeaderFooter             bool
	Header, Footer           string // HTML
}

type PaperSize struct{ Width, Height float64 }

// Recorder is a Page whose browser makes videos by itself, as fragmented mp4 files.
type Recorder interface {
	// Record films the page from now on. Several recordings can run at once. In PageOpened,
	// it begins before the page runs a script.
	Record(v Video) Recording
}

// Video says how to film. The picture keeps the shape of the page inside Size.
type Video struct {
	Size Size
	Rate int // the most pictures in one second
}

// Recording is a video that the browser is making. It ends with the page, and what Copy did not
// get by then is lost. A crash of the page does not end it.
type Recording interface {
	// Copy writes what is new, which can be nothing. A browser hands a video over in large
	// parts, one every few seconds.
	Copy(ctx context.Context, to io.Writer) error

	// Stop ends the video and writes the rest, when it has what the page shows. The browser
	// repeats the last picture at the end, so the file tells how old that is: when it is older than
	// rest, nothing proves that the video has the last change of the page. rest can be longer than
	// the video, and is less than 0 when the page has not drawn although it could.
	//
	// Without to, the rest of the file is thrown away at once.
	Stop(ctx context.Context, to io.Writer) (rest time.Duration, err error)
}

// Watchable is a Page of which several can take pictures at once.
type Watchable interface {
	// Watch gives pictures to receive, as SetFilm does, until stop or the end of the page.
	Watch(ctx context.Context, f Film, receive func(FilmFrame)) (stop func(), err error)
}

// Remote is a Browser or a Page to which a program can speak in the protocol of the browser.
type Remote interface {
	// NewSession opens a session that shares nothing with the others. frame is empty for a
	// Browser. A frame has a session only with a process of its own, or else it is ErrShared.
	// receive gets the events, as a Sink does.
	NewSession(ctx context.Context, frame FrameID, receive func(method string, params json.RawMessage)) (Session, error)
}

// Session sends commands as they are. It ends with its browser, page or frame.
type Session interface {
	Send(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, error)

	// Close ends it. When it has ended already, it returns ErrDetached.
	Close(ctx context.Context) error

	// Done is closed at the end, after the last event.
	Done() <-chan struct{}
}

// Coverer is a Page whose browser counts what the page uses of its scripts and styles.
type Coverer interface {
	StartCoverage(ctx context.Context, c Coverage) (Counting, error)
}

// Coverage says what to count.
type Coverage struct {
	Scripts, Styles bool
	Anonymous       bool // scripts without an address
}

// Counting goes on until Stop.
type Counting interface {
	Stop(ctx context.Context) (Counted, error)
}

// Counted is what the last document of the page has used.
type Counted struct {
	Scripts []Script
	Styles  []Style
}

// Script is a script that has run. Functions says how often, as V8 writes it.
type Script struct {
	URL, ID, Source string
	Functions       json.RawMessage
}

// Style is a style sheet with the parts of its text that were used, in order.
type Style struct {
	URL, Text string
	Used      []Range
}

// Range counts bytes. End is behind the last one.
type Range struct{ Start, End int }

// Tracer is a Browser that records what its processes do.
type Tracer interface {
	// StartTrace follows one page, or all with an empty id. Without categories, it takes those
	// that tools for performance read.
	StartTrace(ctx context.Context, page PageID, categories []string, pictures bool) (Trace, error)
}

// Trace goes on until Stop, which writes it as JSON: an object with the list traceEvents, which has
// one event after the other.
type Trace interface {
	Stop(ctx context.Context, to io.Writer) error
}

// Shot is a part of the main frame, in CSS pixels from the corner of its viewport.
type Shot struct {
	Region       Rect
	Zoom         float64 // of the picture; 0 is 1
	BeyondWindow bool    // the region reaches out of the viewport
	Format       string  // png, jpeg or webp
	Quality      int     // of jpeg and webp, 1 to 100; a webp with 100 loses nothing
	Transparent  bool    // without the white behind a page that has no background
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
