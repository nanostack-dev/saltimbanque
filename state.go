package saltimbanque

import (
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
	"github.com/nanostack-dev/saltimbanque/internal/har"
	"github.com/nanostack-dev/saltimbanque/internal/profile"
	"github.com/nanostack-dev/saltimbanque/internal/redact"
)

// The engine keeps one lock per browser, browserState.mu. The driver delivers its events
// one after the other, receive applies them under the lock, and other goroutines read
// under it. Nothing waits for the browser while holding it.
type browserState struct {
	name    BrowserName
	log     *slog.Logger
	clean   *cleanLog // the handler of log
	driver  driver.Browser
	host    host           // nil for a client of NewAPI
	policy  *networkPolicy // nil without the options Dialer and Proxy
	dial    DialFunc       // of the Dialer option
	slowMo  time.Duration  // of the option; 0 without it
	workDir string         // of the option; empty for the directory for temporary files
	lost    chan struct{}  // closed when the browser is gone and every page knows

	performance performance // see ChromiumBrowser.StartTracing

	mu        sync.Mutex
	contexts  map[driver.ContextID]*BrowserContext
	made      int // contexts so far
	scripts   int // the last number of a script, see install
	pages     map[driver.PageID]*Page
	downloads map[driver.DownloadID]*Download
	traffic   map[driver.RequestID]*Request // that run, or whose headers are still to come
	closing   bool
	gone      error            // why the browser cannot be used any more
	own       *profile.Profile // of a client of NewAPI that records something

	closeOnce sync.Once
	closeErr  error
}

type contextState struct {
	browser     *Browser
	driver      driver.Context
	cfg         contextConfig
	policy      *networkPolicy // that of the browser, or its own
	ownedByPage bool           // made by Browser.NewPage: goes away with its page
	persistent  bool           // that of the profile: the browser goes away with it
	shared      bool           // somebody else uses it too: only what we have opened is ours
	arriving    bool           // its open pages come now: one that is slow is for OnPage
	downloadDir string         // as the browser knows it; empty when it is out of reach
	lent        []string       // directories with the files that it has got
	number      int            // counts the contexts of the browser
	heard       chan struct{}  // closed when the functions have heard the last event
	goneCh      chan struct{}  // closed with closed
	markOnce    sync.Once      // of watchMarks
	secretOnce  sync.Once
	secretKnown chan struct{} // closed when there is something that a video must not show

	observers atomic.Pointer[[]*observer] // of actions; nil when nobody watches
	actions   atomic.Int64
	telling   atomic.Pointer[chan struct{}] // closed when the driver has applied watched; nil when it has
	tracing   Tracing
	traced    atomic.Pointer[traceRecording] // nil when nobody records a trace
	api       APIContext

	sourceOnce sync.Once
	script     string // the injected script with the options of the context
	pageScript string // for the page's own world; empty without an engine that runs there

	// Guarded by browserState.mu.
	pages      []*Page             // oldest first, also those not ready yet
	origins    map[string]struct{} // http(s) origins of every committed document
	closing    bool                // Close has begun
	closed     bool                // there will be no page any more
	finished   bool                // see finish
	on         topics              // of all pages
	onClosed   topic[func(*BrowserContext)]
	recorders  []*func(*Request)                            // see record
	calls      []*func(*har.Entry, *exchange, *APIResponse) // see recordCalls
	hars       []*harRecording
	videos     []*Video
	onWorker   topic[func(*Worker)]
	workers    []*Worker // service workers, oldest first
	follows    bool      // somebody wants the service workers
	speaking   int       // pages whose functions have not heard everything
	wanted     int       // see allowDownloads
	allowing   bool      // the browser allows downloads: one that begins before was refused
	downloaded int64     // bytes of the files that somebody wanted
	scripts    scripts
	routes     routes
	logins     *logins // nil without credentials
	clock      clockState
	passkeys   passkeyState
	settings   driver.Settings // of the pages that have none of their own
	// permissions are those granted, for an origin, or for all under "".
	permissions map[string][]string
	secrets     redact.Set    // see AddSecrets
	callbacks   callbackQueue // of onClosed, and of the requests of service workers
	watched     driver.Watch

	closeOnce sync.Once
	closeErr  error
}

type pageState struct {
	browser *Browser
	context *BrowserContext
	driver  driver.Page
	id      driver.PageID
	opener  *Page
	hidden  bool   // a storage page, or a tab that is only a download: the program does not see it
	video   *Video // nil without RecordVideo
	hooks   testHooks
	calls   atomic.Int64 // numbers the calls of the injected script
	input   inputState
	capture turn // one screenshot at a time
	gesture turn // one click, drag or text at a time, from the aim to the proof

	counting counting // see ChromiumPage.StartCoverage

	// Guarded by browserState.mu.
	main     *Frame
	frameIDs map[driver.FrameID]*Frame
	requests map[driver.NavigationID]*Request // of the documents of all frames
	barriers map[*navBarrier]struct{}
	changed  chan struct{} // closed at the next state change, nil when nobody waits

	ariaCount int  // the last number that a snapshot with refs gave to a document
	ariaMain  bool // the main frame had one: its next document gets a number

	ready     chan struct{} // closed when the page can be used, or never will be
	readyDone bool
	initErr   error
	earlier   bool          // was opening before the Popup or Download call that waits now
	closing   bool          // Close has begun
	asked     bool          // the program let it close, see RunBeforeUnload
	gone      error         // why the page cannot be used any more
	goneCh    chan struct{} // closed with gone
	detached  chan struct{} // closed when the tab is gone

	on         topics
	workers    []*Worker // oldest first
	callbacks  callbackQueue
	held       bool          // the functions that listen for new pages have not returned: callbacks waits
	used       bool          // an action has started while it was held
	introduced chan struct{} // closed when they have
	heard      chan struct{} // closed when the functions have heard the crash or the close
	closeHeard chan struct{} // closed when they have heard the close
	memory     history
	remarks    string // see remark

	dialog    *Dialog                      // the open dialog that has no answer
	dialogs   map[driver.DialogID]*Dialog  // not closed yet
	dialogSeq int                          // counts dialogs, to notice one that opened and closed
	refused   bool                         // a dialog has just refused a navigation, see awaitRefusal
	asking    []*hook[func(*Dialog) error] // of Page.Dialog, each for one dialog

	overlays     []*overlay // of AddLocatorHandler
	highlights   highlights
	scene        scene
	cast         cast
	overlayCount int64
	overlayRuns  bool // one of the functions runs: nobody looks for overlays

	requestLookouts  []*lookout[*Request]
	responseLookouts []*lookout[*Response]
	leases           int // content that must stay, see keep and keepBodies
	copies           int // of content, on their way

	popupWaiters    []*waiter[*Page]
	downloadWaiters []*waiter[*Download]
	chooserWaiters  []*waiter[*FileChooser]
	choosing        int                  // calls of FileChooser
	choosers        map[int]*FileChooser // the last ones, for their locators
	chooserCount    int
	downloads       int // announced by the browser
	contentTags     map[string]func()
	own             emulation
	scripts         scripts
	routes          routes
	running         int // functions of Expose
	sockets         sockets
	lostClick       lostClick // note about the last click, for errors
}
