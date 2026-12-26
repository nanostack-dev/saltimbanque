package chromium

import (
	"encoding/json"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

const interceptChoosers = "Page.setInterceptFileChooserDialog"

// choosers reports whether file choosers go to the engine. In a browser with a window they
// always do, because the one of the system would wait for a person.
func (p *Page) choosers(w driver.Watch) bool { return w.Choosers || p.browser.options.Headed }

// onFileChooser asks for the input at once: a page may not hold it anywhere else.
func (s *session) onFileChooser(raw json.RawMessage) {
	p := s.page
	e := decode[struct {
		Frame driver.FrameID `json:"frameId"`
		Mode  string         `json:"mode"`
		Input int            `json:"backendNodeId"`
	}](raw)
	f := p.frames[e.Frame]
	if f == nil || e.Input == 0 || !p.watch.Choosers {
		return // window.showOpenFilePicker has no input
	}
	w := f.worlds[driver.Utility]
	if w == nil {
		return // the document is gone
	}
	w.session.Send("DOM.resolveNode", params{"backendNodeId": e.Input, "executionContextId": w.id}, func(raw json.RawMessage, err error) {
		p.change(func() {
			if err != nil || f.worlds[driver.Utility] != w {
				return
			}
			object := decode[struct {
				Object remoteObject `json:"object"`
			}](raw).Object
			p.tell(driver.FileChooserOpened{Frame: f.id, World: w, Input: *w.object(object.ObjectID), Multiple: e.Mode == "selectMultiple"})
		})
	})
}
