package steps

// The tables hold what people write who know Playwright, Cypress, Selenium,
// Testing Library or another YAML format, and what to write here. A word stands
// as bare returns it: double_click and doubleClick are doubleclick.
//
// The advice starts with a key that is allowed at that place. "a|b" is for words
// that mean different keys at different places: the first allowed one counts. An
// advice that starts with "there is no" explains what does not exist.

const (
	noWait   = "there is no fixed wait: every step waits for its element, and expect waits until the page shows something"
	noScroll = "there is no scroll step: every step scrolls to its element"
	noScript = "there is no step that runs JavaScript: do what a person does on the page, or write a Go test"
	noReload = "there is no reload step: write goto with the same address"
	noFocus  = "there is no focus step: fill focuses its element, and so does press with on"
	noIf     = "there is no condition: only a click can be skipped, with optional: true and timeout_ms"
	noLoop   = "there is no loop: write each step, or run the file once for each value"
	noFind   = `there is no step that finds an element: the verb holds it, such as click: button "Save"`
	noSwitch = "there is no switch step: write page or frame under each step that happens there"
	noDialog = "there is no dialog step: write dialog: accept under the click that opens it"
	noClose  = "there is no close step: the program that runs the file closes its pages"
	noLog    = "there is no log step: write name under a step to label it in the report"
	noHTTP   = "there is no step for requests: check what the page shows, or write responds under the step that sends one"
	toMock   = "mock, to answer requests in place of the server"
	noCookie = "there is no step for cookies: the program that runs the file sets them"
	noVideo  = "there is no step for a video: write video: true at the top of the file"
	noResize = "there is no resize step: write viewport: 1280x720 at the top of the file"
	noImport = "there is no way to include another file: write its steps here"
	noForce  = "there is no force: a step fails when a person could not do it either"
	noText   = `there is no text here: write it in the element, such as {text: "Sign in"}`
	noLabel  = "there is no label here: write it in the element, such as {label: Password}"
	noSource = "there is no source here: the verb holds the element that is dragged, such as drag: button \"Move\""
	noXPath  = "there is no xpath: use a role and a name, a text or css"
)

// verbWords are for the verb of a step.
var verbWords = map[string]string{
	"tap": "click", "tapon": "click", "clickon": "click", "leftclick": "click",
	"dblclick": "click with count: 2", "doubleclick": "click with count: 2", "tripleclick": "click with count: 3",
	"rightclick": "click with button: right", "contextclick": "click with button: right",
	"submit": "click on the button, or press: Enter",

	"type": "fill", "typetext": "fill", "input": "fill", "inputtext": "fill", "enter": "fill, or press: Enter for the key",
	"entertext": "fill", "sendkeys": "fill", "presssequentially": "fill", "setvalue": "fill", "write": "fill",
	"fillin": "fill", "paste": "fill", "clear": `fill with value: ""`, "cleartext": `fill with value: ""`,

	"navigate": "goto", "navigateto": "goto", "open": "goto", "openurl": "goto", "visit": "goto", "browse": "goto",
	"load": "goto", "url": "goto", "reload": noReload, "refresh": noReload, "back": "go: back", "goback": "go: back",
	"forward": "go: forward", "goforward": "go: forward", "history": "go: back, or go: forward",

	"fastforward": "clock with {fast_forward: 30m}", "runfor": "clock with {run_for: 10s}",
	"pauseat": "clock with {pause_at: ...}", "setfixedtime": "clock with {fixed_time: ...}", "setsystemtime": "clock with {system_time: ...}",
	"usefaketimers": "clock", "settime": "clock", "freezetime": "clock with {fixed_time: ...}",

	"assert": "expect", "verify": "expect", "see": "expect", "shouldsee": "expect", "should": "expect",
	"assertvisible": "expect", "tobevisible": "expect", "toexist": "expect", "tobeinthedocument": "expect",
	"isvisible": "expect", "isdisplayed": "expect", "waitfor": "expect", "waituntil": "expect",
	"waitforselector": "expect", "waitforelement": "expect", "waitforvisible": "expect",
	"assertnotvisible": "expect with state: hidden", "notvisible": "expect with state: hidden",
	"dontsee": "expect with state: hidden", "tobehidden": "expect with state: hidden",
	"waitforhidden": "expect with state: hidden", "waitforelementtoberemoved": "expect with state: hidden",
	"tobeenabled": "expect with state: enabled", "tobedisabled": "expect with state: disabled",
	"tobechecked": "expect with state: checked", "tobefocused": "expect with state: focused",
	"asserttext": "expect with text or contains", "expecttext": "expect with text or contains",
	"tohavetext": "expect with text", "tohavetextcontent": "expect with contains", "tocontaintext": "expect with contains",
	"waitfortext": "expect with contains", "tohavevalue": "expect with value", "tohavecount": "expect with count",
	"asserturl": "expect: page with url", "expecturl": "expect: page with url", "tohaveurl": "expect: page with url",
	"waitforurl": "expect: page with url", "waitfornavigation": "expect: page with url",
	"tohavetitle":         "expect: page with title",
	"tomatchariasnapshot": "expect with aria", "ariasnapshot": "expect with aria",
	"waitforloadstate": "there is no wait for a load: goto waits for it, and expect waits until the page shows something",

	"wait": noWait, "sleep": noWait, "pause": noWait, "delay": noWait, "waitfortimeout": noWait, "implicitlywait": noWait,

	"key": "press", "keys": "press", "presskey": "press", "keypress": "press", "keyboard": "press", "keydown": "press",
	"hotkey": "press", "shortcut": "press", "tab": "press: Tab",
	"choose": "select", "pick": "select", "selectoption": "select", "selectoptions": "select",
	"selectbyvisibletext": "select with option", "selectbyvalue": "select with value", "selectbyindex": "select with index",
	"tick": "check", "setchecked": "check", "untick": "uncheck", "toggle": "check or uncheck",
	"mouseover": "hover", "moveto": "hover", "movetoelement": "hover", "unhover": "hover over another element",
	"setinputfiles": "upload", "attachfile": "upload", "selectfile": "upload", "uploadfile": "upload", "choosefile": "upload",
	"extract": "read", "save": "read", "store": "read", "get": "read, or goto for an address", "gettext": "read",
	"innertext": "read", "textcontent": "read", "inputvalue": "read", "getvalue": "read",
	"getattribute": "read with attribute", "takescreenshot": "screenshot", "savescreenshot": "screenshot", "snapshot": "screenshot",

	"scroll": noScroll, "scrollto": noScroll, "scrollby": noScroll, "scrollintoview": noScroll, "scrolldown": noScroll,
	"scrollintoviewifneeded": noScroll, "swipe": noScroll, "mousewheel": noScroll,
	"dragto": "drag", "draganddrop": "drag", "drop": "drag", "dragby": "drag with by", "movemouse": "hover, or drag with by",
	"evaluate": noScript, "eval": noScript, "execute": noScript, "executescript": noScript, "script": noScript,
	"js": noScript, "javascript": noScript, "run": noScript,
	"focus": noFocus, "blur": noFocus,
	"if": noIf, "when": noIf, "unless": noIf, "else": noIf,
	"loop": noLoop, "for": noLoop, "foreach": noLoop, "repeat": noLoop, "while": noLoop, "retry": noLoop,
	"locator": noFind, "find": noFind, "findelement": noFind, "getbyrole": noFind, "getbytext": noFind, "getbylabel": noFind,
	"getbylabeltext": noFind, "getbyplaceholder": noFind, "getbyplaceholdertext": noFind, "getbytestid": noFind,
	"getbyalttext": noFind, "getbytitle": noFind, "getbydisplayvalue": noFind,
	"switchto": noSwitch, "switchtoframe": noSwitch, "switchtowindow": noSwitch, "switchtotab": noSwitch,
	"switchtopage": noSwitch, "bringtofront": noSwitch, "framelocator": noSwitch,
	"alert": noDialog, "acceptalert": noDialog, "dismissalert": noDialog, "switchtoalert": noDialog, "handledialog": noDialog,
	"close": noClose, "closepage": noClose, "closetab": noClose, "quit": noClose,
	"log": noLog, "print": noLog, "echo": noLog, "comment": noLog,
	"request": noHTTP, "api": noHTTP, "waitforrequest": noHTTP, "waitforresponse": noHTTP,
	"intercept": toMock, "route": toMock, "stub": toMock, "fulfill": toMock, "mocks": "mock", "mockresponse": toMock, "mockapi": toMock,
	"setcookie": noCookie, "addcookies": noCookie, "clearcookies": noCookie, "localstorage": noCookie,
	"resize": noResize, "viewport": noResize, "setviewportsize": noResize, "maximizewindow": noResize,
	"video": noVideo, "recordvideo": noVideo, "record": noVideo, "recording": noVideo, "film": noVideo, "screencast": noVideo,
	"include": noImport, "import": noImport, "use": noImport,
}

// optionWords are for the other keys of a step.
var optionWords = map[string]string{
	"with": "text|value", "content": "text|value", "text": "option|value|" + noText, "label": "option|" + noLabel, "choice": "option",
	"visibletext": "option", "equals": "text", "equal": "text", "is": "text", "exacttext": "text", "havetext": "text",
	"tohavetext": "text", "ariasnapshot": "aria", "accessibility": "aria", "include": "contains", "includes": "contains", "containstext": "contains", "hastext": "contains",
	"tocontaintext": "contains", "regex": "matches", "regexp": "matches", "pattern": "matches", "match": "matches",
	"not": "state: hidden", "notvisible": "state: hidden", "gone": "state: hidden", "missing": "state: hidden",
	"visible": "state: visible", "exists": "state: visible", "hidden": "state: hidden", "enabled": "state: enabled",
	"disabled": "state: disabled", "checked": "state: checked", "unchecked": "state: unchecked", "focused": "state: focused",
	"length": "count", "clicks": "count", "clickcount": "count", "times": "count", "address": "url",

	"timeout": "timeout_ms", "wait": "timeout_ms", "waitfor": "timeout_ms", "seconds": "timeout_ms", "delay": "timeout_ms",
	"ifexists": "optional|" + noIf, "ifpresent": "optional|" + noIf, "ifvisible": "optional|" + noIf, "if": "optional|" + noIf,
	"when": "optional|" + noIf, "continueonerror": "optional|" + noIf, "ignoreerror": "optional|" + noIf,
	"force": noForce, "retry": "timeout_ms", "retries": "timeout_ms", "repeat": "count|" + noLoop,
	"iframe": "frame", "in": "within", "inside": "within", "parent": "within", "scope": "within", "container": "within",
	"tab": "page", "window": "page", "description": "name", "comment": "name",
	"target": "on|to", "element": "on", "selector": "on",
	"onto": "to", "dropon": "to", "destination": "to", "distance": "by", "delta": "by", "source": noSource,

	"file": "files", "filename": "files", "path": "files", "paths": "files",
	"popup": "opens", "newtab": "opens", "newpage": "opens", "download": "downloads",
	"alert": "dialog", "confirm": "dialog", "prompt": "dialog", "accept": "dialog",
	"modifier": "modifiers", "mousebutton": "button", "offset": "position|by", "at": "position",
	"as": "save_as", "into": "save_as", "to": "save_as", "save": "save_as", "store": "save_as", "variable": "save_as", "alias": "save_as",
	"response": "responds", "waitforresponse": "responds", "request": "responds", "status": "responds",
	"attr": "attribute", "property": "attribute", "private": "secret", "sensitive": "secret",
	"role":        "there is no role here: write it in the element, such as {role: button, name: Save}",
	"css":         `there is no css here: write it in the element, such as {css: ".cart"}`,
	"alt":         "there is no alt here: write it in the element, such as {alt: Company logo}",
	"testid":      "there is no testid here: write it in the element, such as {testid: total}",
	"placeholder": "there is no placeholder here: write it in the element, such as {placeholder: Search}",
	"nth":         "there is no nth here: write it in the element, such as {role: button, nth: 0}",
	"first":       "there is no first here: write nth in the element, such as {role: button, nth: 0}",
	"last":        "there is no last here: write nth in the element, such as {role: button, nth: -1}",
	"exact":       "there is no exact here: write it in the element, such as {text: Save, exact: false}",
}

// targetWords are for the keys of an element.
var targetWords = map[string]string{
	"id": `css: "#the-id"`, "class": `css: ".the-class"`, "classname": `css: ".the-class"`, "tag": "css", "tagname": "css",
	"selector": "css", "cssselector": "css", "locator": "css", "xpath": noXPath,
	"datatestid": "testid", "getbytestid": "testid", "datatest": `css: "[data-test=the-id]"`, "datacy": `css: "[data-cy=the-id]"`,
	"arialabel": "label", "getbylabel": "label", "getbylabeltext": "label", "accessiblename": "name", "getbyrole": "role",
	"linktext": "role: link, with name", "innertext": "text", "getbytext": "text", "contains": "text with exact: false",
	"alttext": "alt", "getbyalttext": "alt", "getbytitle": "title", "getbyplaceholder": "placeholder",
	"placeholdertext": "placeholder", "getbyplaceholdertext": "placeholder", "type": "role", "filter": "has_text",
	"first": "nth: 0", "last": "nth: -1", "index": "nth", "eq": "nth",
	"matches": `there is no matches here: put it inside a text, such as {text: {matches: "^Order"}}`,
	"level":   "there is no level: a heading is found by its name",
	"value":   "there is no value here: write it on the next line, under the verb",
	"within":  "there is no within here: write it on the next line, under the verb",
	"frame":   "there is no frame here: write it on the next line, under the verb",
	"state":   "there is no state here: write it on the next line, under expect",
	"timeout": "there is no timeout here: write timeout_ms on the next line, under the verb", "timeoutms": "there is no timeout_ms here: write it on the next line, under the verb",
	"displayvalue": "there is no way to find a field by its value: use its label", "getbydisplayvalue": "there is no way to find a field by its value: use its label",
}

// overlayWords are for the entries of overlays.
var overlayWords = map[string]string{
	"if": "when", "visible": "when", "overlay": "when", "locator": "when", "handler": "click", "do": "click", "then": "click",
	"close": "click", "dismiss": "click", "button": "click", "iframe": "frame", "within": "there is no within here: a target can hold has_text and css",
}

// scriptWords are for the keys at the top of the file.
var scriptWords = map[string]string{
	"vars": "inputs", "variables": "inputs", "params": "inputs", "parameters": "inputs", "env": "inputs",
	"chrome": "browser: chromium", "browsername": "browser", "engine": "browser",
	"url": "base_url", "baseuri": "base_url", "host": "base_url", "title": "name", "description": "name",
	"size": "viewport", "resolution": "viewport", "windowsize": "viewport", "viewportsize": "viewport",
	"phone": "device", "emulate": "device", "mobile": "device", "devicename": "device", "theme": "color_scheme", "darkmode": "color_scheme: dark",
	"location": "geolocation", "coordinates": "geolocation", "permission": "permissions", "grantpermissions": "permissions",
	"language": "locale", "lang": "locale", "tz": "timezone", "timezoneid": "timezone", "timeout": "timeout_ms",
	"time": "clock", "now": "clock", "date": "clock", "faketime": "clock", "starttime": "clock",
	"test": "steps", "tests": "steps", "flow": "steps", "actions": "steps", "commands": "steps", "scenario": "steps",
	"mock": "mocks", "routes": "mocks", "intercept": "mocks", "stubs": "mocks",
	"auth": "http_credentials", "basicauth": "http_credentials", "httpauth": "http_credentials", "credentials": "http_credentials", "login": "http_credentials",
	"overlay": "overlays", "popups": "overlays", "banners": "overlays", "handlers": "overlays",
	"recordvideo": "video", "record": "video", "recording": "video", "film": "video", "screencast": "video",
	"pageerrors": "fail_on_page_errors", "pageerror": "fail_on_page_errors", "onpageerror": "fail_on_page_errors", "failonpageerror": "fail_on_page_errors", "failonerrors": "fail_on_page_errors",
	"failonerror": "fail_on_page_errors", "errors": "fail_on_page_errors", "uncaughterrors": "fail_on_page_errors", "uncaughtexception": "fail_on_page_errors", "javascripterrors": "fail_on_page_errors",
	"allowpageerrors": "fail_on_page_errors with allow", "ignoreerrors": "fail_on_page_errors with allow",
	"include": noImport, "import": noImport, "cookies": noCookie, "headers": "there is no key for headers: the program that runs the file sets them",
}

const (
	noFieldRole = "there is no role for this field: use its label, such as {label: Password}"
	noTagRole   = `there is no role for this element: use its text, such as {text: "Sign in"}, or css`
)

var roleWords = map[string]string{
	"input": "textbox", "field": "textbox", "textfield": "textbox", "inputfield": "textbox", "textarea": "textbox",
	"password": noFieldRole, "passwordfield": noFieldRole, "date": noFieldRole, "datefield": noFieldRole, "file": noFieldRole,
	"dropdown": "combobox", "select": "combobox", "image": "img", "picture": "img", "icon": "img", "logo": "img",
	"a": "link", "anchor": "link", "hyperlink": "link", "btn": "button", "submit": "button", "header": "heading or banner",
	"title": "heading", "h1": "heading", "h2": "heading", "h3": "heading", "h4": "heading", "nav": "navigation",
	"modal": "dialog", "popup": "dialog", "window": "dialog", "toast": "status or alert", "notification": "status or alert",
	"message": "status or alert", "error": "alert", "radiobutton": "radio", "toggle": "switch", "item": "listitem",
	"li": "listitem", "ul": "list", "ol": "list", "tr": "row", "td": "cell", "th": "columnheader", "p": "paragraph",
	"section": "region", "footer": "contentinfo", "sidebar": "complementary", "aside": "complementary", "range": "slider",
	"number": "spinbutton", "numberfield": "spinbutton", "div": noTagRole, "span": noTagRole, "element": noTagRole,
}

var stateWords = map[string]string{
	"shown": "visible", "present": "visible", "exists": "visible", "displayed": "visible", "attached": "visible",
	"gone": "hidden", "missing": "hidden", "absent": "hidden", "detached": "hidden", "removed": "hidden",
	"invisible": "hidden", "notvisible": "hidden", "notpresent": "hidden", "notdisplayed": "hidden",
	"selected": "checked", "notchecked": "unchecked", "clickable": "enabled", "active": "focused",
	"empty": `there is no state for it: write text: "" or value: ""`,
}

var keyWords = map[string]string{
	"ctrl": "Control", "cmd": "Meta", "command": "Meta", "win": "Meta", "super": "Meta", "option": "Alt", "opt": "Alt",
	"cmdorctrl": "ControlOrMeta", "commandorcontrol": "ControlOrMeta", "mod": "ControlOrMeta",
	"esc": "Escape", "return": "Enter", "del": "Delete", "up": "ArrowUp", "down": "ArrowDown", "left": "ArrowLeft",
	"right": "ArrowRight", "spacebar": "Space", "pgup": "PageUp", "pgdn": "PageDown", "pgdown": "PageDown",
}

// wordsOf gives the table for the value of a key.
var wordsOf = map[string]map[string]string{"role": roleWords, "state": stateWords, "browser": browserWords, "quality": qualityWords, "go": directionWords}

var browserWords = map[string]string{"chrome": "chromium", "edge": "chromium", "msedge": "chromium", "gecko": "firefox", "safari": "webkit"}

var qualityWords = map[string]string{
	"best": "high", "max": "high", "good": "high", "full": "high", "normal": "medium", "default": "high", "middle": "medium",
	"min": "low", "small": "low", "worst": "low",
}
