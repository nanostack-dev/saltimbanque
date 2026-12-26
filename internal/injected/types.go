package injected

import (
	"encoding/json"

	"github.com/nanostack-dev/saltimbanque/internal/aria"
)

// The adapter rejects a call when a field is absent, because Playwright's script
// reads an absent field as false or "not asked". So no field here may ever have
// omitempty: types_test.go checks that.

// Status says how a call ended.
type Status string

const (
	OK        Status = "ok"
	Missing   Status = "missing"   // nothing matches
	Ambiguous Status = "ambiguous" // a strict query has several matches
	NotReady  Status = "notready"  // hidden, disabled, moving, without focus: see State
	Covered   Status = "covered"   // another element would get the click
	Detached  Status = "detached"  // the held element left the page: look it up again
	Unmet     Status = "unmet"     // the expectation does not hold yet
	Overlaid  Status = "overlaid"  // nothing was done, because the overlay with the number ID is visible
	Failed    Status = "failed"    // final: a wrong selector or the wrong kind of element
)

// Retriable tells whether the same call can succeed later.
func (s Status) Retriable() bool { return s != OK && s != Ambiguous && s != Failed }

// AmbiguityMS is how long several matches must last before a strict query fails:
// two views overlap during a route change.
const AmbiguityMS = 300

// Query names an element, by selector or by the id of an earlier result, and
// bounds the time that one call may poll. The first look always runs.
type Query struct {
	Selector     string `json:"selector"` // for one frame: without enter-frame
	ID           int64  `json:"id"`       // 0: use Selector
	Strict       bool   `json:"strict"`
	FrameVisible bool   `json:"frameVisible"` // false when an iframe on the way is hidden
	FrameInert   Inert  `json:"frameInert"`   // of the iframe around the document
	BudgetMS     int    `json:"budgetMs"`     // keep it at 1000 or less, then call again
	AmbiguityMS  int    `json:"ambiguityMs"`  // may extend the budget
	Yield        bool   `json:"yield"`        // answer as soon as something in the page must change first, do not wait for it

	Overlays []Overlay `json:"overlays"` // that must be closed first; null for none
}

// Overlay is something that covers a page, such as a cookie banner. Every look of a call
// asks for it before it does anything.
type Overlay struct {
	ID       int64  `json:"id"` // not of an element: Go numbers them
	Selector string `json:"selector"`
	Wait     bool   `json:"wait"` // somebody has closed it: wait until it is gone
}

// Inert says why an iframe takes no input, in the words of the adapter that saw it:
// it is only handed on. null means that it takes input.
type Inert = json.RawMessage

// Match describes one element for an error message.
type Match struct {
	Selector string `json:"selector"` // an engine string that finds only this element
	Preview  string `json:"preview"`  // <button id="b1">Save</button>
	Note     string `json:"note"`     // why it is listed: "its role is link"
	Around   string `json:"around"`   // what a person reads together with the element
}

// Result is the part that all results share.
type Result struct {
	Status  Status  `json:"status"`
	Reason  string  `json:"reason"` // half a sentence, for people: "disabled by <fieldset>"
	State   string  `json:"state"`  // the state that NotReady waits for
	ID      int64   `json:"id"`     // the element, for later calls; 0 when there is none
	Count   int     `json:"count"`  // elements that match
	Matches []Match `json:"matches"`
}

// Point is a position in CSS pixels, relative to the viewport of the frame.
type Point struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// Rect is a box in the same coordinates as Point.
type Rect struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

// ResolveArgs waits for an element without any check of its state.
type ResolveArgs struct {
	Query
	IFrame bool `json:"iframe"` // fail when the element is not an iframe
}

// ResolveResult also says whether the element, and every iframe above, is visible.
type ResolveResult struct {
	Result
	Visible bool  `json:"visible"`
	Inert   Inert `json:"inert"` // of an iframe: for the queries inside
}

// States that TargetArgs can wait for.
const (
	StateVisible   = "visible"
	StateEnabled   = "enabled"
	StateEditable  = "editable"
	StateStable    = "stable" // same box in two frames, or an endless animation
	StateNotInert  = "non-inert"
	StateChecked   = "checked"
	StateUnchecked = "unchecked"
)

// StateInView is in the answer of Target when no scrolling shows the element.
const StateInView = "in viewport"

// StateFocused is in the answer of Focus and Fill for an element that does not get the
// focus now, and StateFocusable for one that can never have it, such as a plain div.
const (
	StateFocused   = "focused"
	StateFocusable = "focusable"
)

// How Aim protects the action.
const (
	GuardNone  = ""      // no hit test: force, screenshots
	GuardMouse = "mouse" // hit test now, and again when the press arrives
	GuardTouch = "touch" // the same for a tap, whose click comes when the touch is over
	GuardHover = "hover" // the same for mousemove
	GuardDrag  = "drag"  // hit test now only: the dragged element covers the target
)

// How Aim may scroll.
const (
	ScrollAuto = "auto" // only when the element cannot be hit where it is
	ScrollNone = "none"
)

// Aim asks for a point to click, and arms the guard for it in the same task.
type Aim struct {
	Position *Point `json:"position"` // from the padding box; nil: a visible point
	Scroll   string `json:"scroll"`
	Guard    string `json:"guard"`
	Trial    bool   `json:"trial"`   // the guard swallows the whole gesture
	Hovered  int64  `json:"hovered"` // element that was StopResult.Stale: ask the locator when the mouse arrives, not at the press
}

// TargetArgs waits until an element has all states and, with Aim, can be hit.
type TargetArgs struct {
	Query
	States []string `json:"states"`
	Aim    *Aim     `json:"aim"`
	Found  int64    `json:"found"` // element that Selector has found just now, or 0: it saves the first search. OK is never said without one
}

// ScriptsArgs waits for an element, and asks what the first input to it has to wait for.
type ScriptsArgs struct {
	Query
	Press   *Aim  `json:"press"`   // of a mouse button; nil: another event
	GraceMS int64 `json:"graceMs"` // time for the scripts of the document after they have loaded
}

// ScriptsResult is OK with the element.
type ScriptsResult struct {
	Result
	Works  bool    `json:"works"`  // without a script, like a link
	LeftMS float64 `json:"leftMs"` // time that the scripts still have to add listeners
}

// TargetResult is OK when the action can go on at once.
type TargetResult struct {
	Result
	Point    Point  `json:"point"`    // where to click; for Covered, the covered point
	Guard    int64  `json:"guard"`    // for StopArgs; 0 when no guard was armed
	Moving   bool   `json:"moving"`   // the element has an endless animation
	Scrolled bool   `json:"scrolled"` // iframe positions read before are now wrong
	Cover    string `json:"cover"`    // preview of the element in the way
}

// FinishArgs asks for a second press and release after StopResult.Strayed. The guard
// hides the second press from the page, so it sees one whole gesture.
type FinishArgs struct {
	Guard int64 `json:"guard"`
}

// FinishResult is OK with the point of the second press, relative to the frame. The
// other statuses are those of TargetResult.
type FinishResult struct {
	Result
	Point Point  `json:"point"`
	Cover string `json:"cover"`
}

// StopArgs removes the guard and reads its verdict. Send it only after every
// mouse command was answered: earlier, it can overtake the events.
type StopArgs struct {
	Guard int64 `json:"guard"`
	Keep  bool  `json:"keep"` // only read the verdict: more events follow
	Drop  bool  `json:"drop"` // the action is over: remove the guard also when it would stay
}

// StopResult says what became of the gesture. Press again only when Missed is
// true: then the page saw no part of it. When it is Silent, the press went to another
// frame, or a dialog took it; Framed tells when that frame is the target.
// When Arrived is true and Clicked is not, the element changed during the press, and
// that is often what the page wants.
type StopResult struct {
	Status    Status   `json:"status"` // Missing: the document or the guard is gone
	Reason    string   `json:"reason"` // why it was missed
	Missed    bool     `json:"missed"`
	Swallowed bool     `json:"swallowed"` // missed or a trial
	Arrived   bool     `json:"arrived"`   // a press event reached the element
	Clicked   bool     `json:"clicked"`   // click, auxclick or contextmenu reached it too
	Declined  bool     `json:"declined"`  // the page cancelled the touch, so the browser sends no click
	Strayed   bool     `json:"strayed"`   // the element moved away from the release, which the page did not see: the guard stays, use Finish
	Attached  bool     `json:"attached"`  // the element is still in the page
	Disabled  bool     `json:"disabled"`  // it is disabled now
	Downloads bool     `json:"downloads"` // the click was on a link that is a download
	Framed    bool     `json:"framed"`    // the point is in an iframe inside the element: no event comes here
	Stuck     bool     `json:"stuck"`     // missed, because the browser holds an earlier finger: use Free
	Stale     bool     `json:"stale"`     // missed, because the locator does not find the element any more
	Cover     string   `json:"cover"`
	Silent    bool     `json:"silent"` // no event at all since the verdict before: the guard stays
	Held      bool     `json:"held"`   // the release has not come: the guard stays
	Events    []string `json:"events"` // types of the first ones, in order
}

// FreeArgs prepares the outermost document of a process for a swipe that makes the browser let
// go of a finger, and cleans up after it.
type FreeArgs struct {
	On bool `json:"on"`
}

// StrayArgs asks what got a press that came without a guard.
type StrayArgs struct {
	Selector string `json:"selector"`
}

// HitTestArgs asks whether a point in this frame hits the element. Use it on the
// iframe elements around a target.
type HitTestArgs struct {
	ID    int64 `json:"id"`
	Point Point `json:"point"`
}

// HitTestResult is OK, Covered or Detached.
type HitTestResult struct {
	Result
	Cover string `json:"cover"`
}

// Where FocusArgs puts the caret when the element did not have the focus.
const (
	CaretKeep  = ""
	CaretStart = "start"
	CaretEnd   = "end"
)

// FocusArgs focuses an element and checks that it worked, so that keys cannot go
// to another field.
type FocusArgs struct {
	Query
	Caret        string `json:"caret"`
	AllowWithin  bool   `json:"allowWithin"`  // for keys: the focus may be on something inside
	AllowNowhere bool   `json:"allowNowhere"` // for keys: the element can never take the focus and no field has it
	Types        bool   `json:"types"`        // for keys that write: wait for a field that is read only because another one was left
}

// FocusResult names the element that has the focus.
type FocusResult struct {
	Result
	Focused bool   `json:"focused"`
	Active  string `json:"active"`
	Lost    bool   `json:"lost"` // of Focused: no element at all has the focus
}

// FocusedArgs asks whether the next key still goes where the text belongs: to the
// element, or to the field that a field for one character has handed the focus to.
type FocusedArgs struct {
	ID       int64  `json:"id"`
	Selector string `json:"selector"` // finds the element again when the page drew it anew
	Secret   bool   `json:"secret"`   // also a move inside the element is wrong
	Settle   bool   `json:"settle"`   // give the page the time to move the focus
}

// IDArgs names an element of an earlier result.
type IDArgs struct {
	ID int64 `json:"id"`
}

// What FillResult tells Go to send.
const (
	InputText   = "text"   // Input.insertText with the value
	InputDelete = "delete" // press Delete: the value is empty
	InputNone   = "none"   // done: the value of a date or color input was set
)

// FillArgs waits until a field can be edited, selects its content and focuses it.
type FillArgs struct {
	Query
	Value string `json:"value"`
	Force bool   `json:"force"`
}

// FillResult is OK only when the field holds the focus.
type FillResult struct {
	Result
	Input  string `json:"input"`
	Kept   string `json:"kept"` // for InputNone, see FilledResult
	Active string `json:"active"`
}

// FilledArgs checks the field of the last Fill after the text was sent.
type FilledArgs struct {
	ID       int64  `json:"id"`
	Selector string `json:"selector"` // finds the field again when the page drew it anew
}

// How much of the value a field kept.
const (
	KeptExact   = "exact"
	KeptChanged = "changed" // a mask, maxlength or a normal form such as 05:15
	KeptEmpty   = "empty"
	KeptOld     = "old"    // the text from before, or a part of it after Clear
	KeptJoined  = "joined" // the old and the new text together
)

// FilledResult never contains the text itself.
type FilledResult struct {
	Result
	Attached bool   `json:"attached"` // the field that got the text is still in the page
	Focused  bool   `json:"focused"`
	Active   string `json:"active"`
	Kept     string `json:"kept"`
	Renamed  bool   `json:"renamed"` // the page saw no text, because the locator did not find the field any more. Fill it again
	Locked   string `json:"locked"`  // why the field did not get the text: it was locked before. Fill it again
}

// SelectTextArgs waits until an element is visible, then selects its text.
type SelectTextArgs struct {
	Query
	Force bool `json:"force"`
}

// DropArgs is what DropFunction puts into the hands of the mouse. Point is relative to
// the viewport of the frame.
type DropArgs struct {
	Files []File            `json:"files"`
	Text  map[string]string `json:"text"`
	Point Point             `json:"point"`
}

// Choice picks an option. All fields that are set must match.
type Choice struct {
	Option *string `json:"option"` // the value or the label
	Label  *string `json:"label"`
	Value  *string `json:"value"`
	Index  *int    `json:"index"`
}

// SelectArgs waits until every choice exists and is enabled, then selects.
type SelectArgs struct {
	Query
	Choices []Choice `json:"choices"` // none: clear the selection
	Force   bool     `json:"force"`
	Trial   bool     `json:"trial"` // check only
}

// SelectResult holds the selected values. Changed is false when they were
// selected before; the page got its events in both cases.
type SelectResult struct {
	Result
	Values  []string `json:"values"`
	Changed bool     `json:"changed"`
}

// UploadArgs checks that a file input takes these files. Files on disk then go
// through DOM.setFileInputFiles on Element(id), others through SetFiles.
type UploadArgs struct {
	Query
	Count     int  `json:"count"`
	Directory bool `json:"directory"`
	Force     bool `json:"force"` // also a disabled input
}

// File is a file with its content.
type File struct {
	Name           string `json:"name"`
	MIMEType       string `json:"mimeType"`
	Base64         []byte `json:"base64"`
	LastModifiedMS int64  `json:"lastModifiedMs"`
}

// ChooseArgs gives files to an input that a page may not have in its document. Without Set it
// only looks whether the input takes them.
type ChooseArgs struct {
	Count     int    `json:"count"`
	Directory bool   `json:"directory"`
	Set       bool   `json:"set"`
	Files     []File `json:"files"`
}

// SetFilesArgs puts files into the input that Upload checked.
type SetFilesArgs struct {
	ID    int64  `json:"id"`
	Files []File `json:"files"`
}

// ExpectedText is what a text must be. Set String or RegexSource.
type ExpectedText struct {
	String              *string `json:"string"`
	RegexSource         *string `json:"regexSource"`
	RegexFlags          string  `json:"regexFlags"`
	MatchSubstring      bool    `json:"matchSubstring"`
	IgnoreCase          bool    `json:"ignoreCase"`
	NormalizeWhiteSpace bool    `json:"normalizeWhiteSpace"` // not applied to a regex
}

// ExpectArgs polls one of Playwright's matchers, such as "to.be.visible".
type ExpectArgs struct {
	Query                         // Strict is not read: only a list may match several
	Expression     string         `json:"expression"`
	ExpressionArg  string         `json:"expressionArg"`
	IsNot          bool           `json:"isNot"`
	ExpectedText   []ExpectedText `json:"expectedText"`
	ExpectedNumber float64        `json:"expectedNumber"`
	UseInnerText   bool           `json:"useInnerText"`
	Pseudo         string         `json:"pseudo"`   // before, after or empty, for "to.have.css"
	Snapshot       bool           `json:"snapshot"` // slow: once, with BudgetMS 0, for the error
	Template       aria.Node      `json:"template"` // for "to.match.aria"
}

// PassesWhenMissing decides without a page, for an iframe that does not exist.
func (a *ExpectArgs) PassesWhenMissing() bool {
	switch a.Expression {
	case "to.be.hidden", "to.be.detached":
		return !a.IsNot
	case "to.be.visible", "to.be.attached", "to.be.in.viewport":
		return a.IsNot
	case "to.have.count":
		return (a.ExpectedNumber == 0) != a.IsNot
	case "to.have.text.array", "to.contain.text.array", "to.have.class.array", "to.contain.class.array":
		return (len(a.ExpectedText) == 0) != a.IsNot
	}
	return false
}

// ExpectResult is OK when the expectation holds, inverted or not.
type ExpectResult struct {
	Result
	Holds    bool            `json:"holds"`    // before IsNot is applied
	Received json.RawMessage `json:"received"` // a string, a list, a number, null or an aria.Tree
	Missing  bool            `json:"missing"`  // no element
	Snapshot string          `json:"snapshot"` // accessibility tree as YAML
}

// What ReadArgs can read. The first four answer at once for all matches.
const (
	ReadCount        = "count"
	ReadInnerTexts   = "inner texts"
	ReadTextContents = "text contents"
	ReadBoxes        = "boxes" // []Rect of the visible matches, to mask a screenshot
	ReadTextContent  = "text content"
	ReadInnerText    = "inner text"
	ReadInnerHTML    = "inner html"
	ReadInputValue   = "input value"
	ReadAttribute    = "attribute" // null when the attribute is absent
	ReadBox          = "box"       // Rect, or null when nothing is drawn
	ReadPreview      = "preview"
	ReadVisible      = "visible" // a missing element is not visible, but hidden
	ReadHidden       = "hidden"
	ReadEnabled      = "enabled"
	ReadDisabled     = "disabled"
	ReadEditable     = "editable"
	ReadChecked      = "checked"
	ReadUnchecked    = "unchecked" // false for a mixed box, as ReadChecked is
	ReadRadio        = "radio"     // is it a radio button
)

// ReadArgs reads one value of an element.
type ReadArgs struct {
	Query
	What string `json:"what"`
	Name string `json:"name"` // of the attribute
}

// ReadResult holds the value as JSON.
type ReadResult struct {
	Result
	Value json.RawMessage `json:"value"`
}

// NormalizeResult is the selector that fits an element best.
type NormalizeResult struct {
	Result
	Selector string `json:"selector"`
}

// DecorateArgs says what lies over the document for who watches it, in place of what the last
// call said. Without anything, nothing is left.
type DecorateArgs struct {
	Overlays []Layer `json:"overlays"`
	Hidden   bool    `json:"hidden"` // the overlays
	Cursor   *Point  `json:"cursor"` // where it is; nil for none
	Mark     *Mark   `json:"mark"`   // of the action that comes now
}

// Layer is HTML that fills the viewport.
type Layer struct {
	ID   string `json:"id"`
	HTML string `json:"html"`
}

// Mark shows an action. The CSS is empty for what is not shown.
type Mark struct {
	ID           int64  `json:"id"` // one that is there already goes on
	Title        string `json:"title"`
	Position     string `json:"position"` // of the title
	DurationMS   int64  `json:"durationMs"`
	Point        *Point `json:"point"`
	Moves        bool   `json:"moves"` // the cursor goes to Point
	Box          *Rect  `json:"box"`
	TitleCSS     string `json:"titleCss"`
	PointCSS     string `json:"pointCss"`
	HighlightCSS string `json:"highlightCss"`
}

// HighlightArgs draws boxes in place of those of the last call. Without any, nothing is left.
type HighlightArgs struct {
	List []Highlighted `json:"list"`
}

// Highlighted is a locator whose elements get a box and a text.
type Highlighted struct {
	Selector string `json:"selector"`
	CSS      string `json:"css"` // for the box
	Text     string `json:"text"`
}

// AriaArgs asks for the accessible content of an element.
type AriaArgs struct {
	Query
	ForAI  bool `json:"forAI"`
	Boxes  bool `json:"boxes"`
	Depth  int  `json:"depth"`  // of the elements that are shown, from 0; -1 is all
	Number int  `json:"number"` // for the refs of a document that has none yet
}

// AriaResult holds the content as an aria.Tree.
type AriaResult struct {
	Result
	Tree    json.RawMessage `json:"tree"`
	BaseURI string          `json:"baseURI"`
	Number  int             `json:"number"`  // that the refs of this document have
	IFrames []AriaIFrame    `json:"iframes"` // whose content belongs into the tree
}

// AriaIFrame is an iframe element in an aria.Tree.
type AriaIFrame struct {
	Ref   string `json:"ref"`
	Depth int    `json:"depth"`
}

// ExplainArgs asks why a selector finds nothing, or how to tell its matches apart.
// It can take 200 ms on a large page: call it once, for the error.
type ExplainArgs struct {
	Selector string `json:"selector"`
}

// ExplainResult has the near matches in Matches. Prefix is the part of the
// selector that still finds PrefixCount elements; it is empty when even the first
// part finds nothing.
type ExplainResult struct {
	Result
	Prefix      string `json:"prefix"`
	PrefixCount int    `json:"prefixCount"`
}
