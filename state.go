package saltimbanque

import (
	"log/slog"
	"sync"
	"sync/atomic"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
	"github.com/nanostack-dev/saltimbanque/internal/redact"
)

// The engine keeps one lock per browser, browserState.mu. The driver delivers its events
// one after the other, receive applies them under the lock, and other goroutines read
// under it. Nothing waits for the browser while holding it.
type browserState struct {
	name   BrowserName
	log    *slog.Logger
	clean  *cleanLog // the handler of log
	driver driver.Browser
	proc   *process
	policy *networkPolicy // nil without the Dialer option
	lost   chan struct{}  // closed when the browser is gone and every page knows

	mu        sync.Mutex
	contexts  map[driver.ContextID]*BrowserContext
	made      int // contexts so far
	scripts   int // the last number of a script, see install
	pages     map[driver.PageID]*Page
	downloads map[driver.DownloadID]*Download
	traffic   map[driver.RequestID]*Request // that run, or whose headers are still to come
	closing   bool
	gone      error // why the browser cannot be used any more

	closeOnce sync.Once
	closeErr  error
}

type contextState struct {
	browser     *Browser
	driver      driver.Context
	cfg         contextConfig
	ownedByPage bool // made by Browser.NewPage: goes away with its page
	downloadDir string
	number      int           // counts the contexts of the browser
	heard       chan struct{} // closed when the functions have heard the last event
	goneCh      chan struct{} // closed with closed

	observers atomic.Pointer[[]*observer] // of actions; nil when nobody watches
	actions   atomic.Int64
	telling   atomic.Pointer[chan struct{}] // closed when the driver has applied watched; nil when it has
	tracing   Tracing

	sourceOnce sync.Once
	script     string // the injected script with the options of the context

	// Guarded by browserState.mu.
	pages      []*Page             // oldest first, also those not ready yet
	origins    map[string]struct{} // http(s) origins of every committed document
	closing    bool                // Close has begun
	closed     bool                // there will be no page any more
	finished   bool                // see finish
	on         topics              // of all pages
	onClosed   topic[func(*BrowserContext)]
	recorders  []*func(*Request) // see record
	speaking   int               // pages whose functions have not heard everything
	wanted     int               // see allowDownloads
	allowing   bool              // the browser allows downloads: one that begins before was refused
	downloaded int64             // bytes of the files that somebody wanted
	scripts    scripts
	secrets    redact.Set    // see AddSecrets
	callbacks  callbackQueue // of onClosed, and of the requests of service workers
	watched    driver.Watch

	closeOnce sync.Once
	closeErr  error
}

type pageState struct {
	browser *Browser
	context *BrowserContext
	driver  driver.Page
	id      driver.PageID
	opener  *Page
	hidden  bool // a storage page, or a tab that is only a download: the program does not see it
	hooks   testHooks
	calls   atomic.Int64 // numbers the calls of the injected script
	input   inputState
	capture turn // one screenshot at a time
	gesture turn // one click, drag or text at a time, from the aim to the proof

	// Guarded by browserState.mu.
	main     *Frame
	frameIDs map[driver.FrameID]*Frame
	requests map[driver.NavigationID]*Request // of the documents of all frames
	barriers map[*navBarrier]struct{}
	changed  chan struct{} // closed at the next state change, nil when nobody waits

	ready     chan struct{} // closed when the page can be used, or never will be
	readyDone bool
	initErr   error
	earlier   bool          // was opening before the Popup or Download call that waits now
	closing   bool          // Close has begun
	gone      error         // why the page cannot be used any more
	goneCh    chan struct{} // closed with gone
	detached  chan struct{} // closed when the tab is gone

	on         topics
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
	asking    []*hook[func(*Dialog) error] // of Page.Dialog, each for one dialog

	requestLookouts  []*lookout[*Request]
	responseLookouts []*lookout[*Response]
	leases           int // content that must stay, see keep and keepBodies
	copies           int // of content, on their way

	popupWaiters    []*waiter[*Page]
	downloadWaiters []*waiter[*Download]
	downloads       int // announced by the browser
	contentTags     map[string]func()
	scripts         scripts
	running         int       // functions of Expose
	lostClick       lostClick // note about the last click, for errors
}
