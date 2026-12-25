package chromium

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/chromium/cdp"
	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

type openDialog struct {
	id      driver.DialogID
	kind    string
	session *session
	shown   string // document of the main frame when it opened
}

func (s *session) onDialogOpening(raw json.RawMessage) {
	p := s.page
	e := decode[struct {
		Type          string `json:"type"`
		Message       string `json:"message"`
		DefaultPrompt string `json:"defaultPrompt"`
	}](raw)
	p.dialogs++
	s.dialog = driver.DialogID(strconv.Itoa(p.dialogs))
	p.dialog = &openDialog{id: s.dialog, kind: e.Type, session: s, shown: p.main.document}
	p.tell(driver.DialogOpened{ID: p.dialog.id, Type: e.Type, Text: e.Message, Default: e.DefaultPrompt})
}

// AnswerDialog answers once. The answer goes to the session that announced the dialog,
// even when its frame is gone by now.
func (p *Page) AnswerDialog(id driver.DialogID, accept bool, text string) {
	p.mu.Lock()
	d := p.dialog
	if d == nil || d.id != id {
		p.mu.Unlock()
		return
	}
	p.dialog = nil
	p.mu.Unlock()
	args := params{"accept": accept}
	if accept {
		args["promptText"] = text
	}
	d.session.cdp.Send("Page.handleJavaScriptDialog", args, func(_ json.RawMessage, err error) {
		if err != nil && strings.Contains(err.Error(), "Not attached to an active page") && d.session.parent == nil {
			time.AfterFunc(commitLimit, func() { p.browser.conn.Post(func() { p.endStuck(d) }) })
		}
	})
}

// commitLimit is how long a page that is being left may take to show its next
// document. It took up to 30 ms, and no event tells that it never will.
const commitLimit = 2 * time.Second

// endStuck ends the page if its next document has not come. When a dialog opens while a
// document of the same process commits, Chromium refuses the answer, and the dialog blocks
// the new document for ever. A document of another process still comes.
func (p *Page) endStuck(d *openDialog) {
	p.change(func() {
		if p.gone || p.main.document != d.shown {
			return
		}
		p.top.cdp.Close(cdp.ErrCrashed)
		p.crashed(fmt.Sprintf("a dialog (%s) opened while the page was left, and Chromium cannot close it: open a new page", d.kind))
	})
}
