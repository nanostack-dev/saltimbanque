package saltimbanque

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/nanostack-dev/saltimbanque/internal/injected"
)

// WebMCP has the tools that a document offers to agents, see https://webmachinelearning.github.io/webmcp.
// The browser has it only with a switch, and only for pages of https and of localhost:
//
//	saltimbanque.WithChromium(saltimbanque.ChromiumOptions{Args: []string{"--enable-features=WebMCP"}})
//
// Otherwise its methods fail with ErrUnsupported.
//
//saltimbanquetest:wrap
type WebMCP struct{ frame *Frame }

// WebMCP has the tools of the main frame.
func (p *ChromiumPage) WebMCP() *WebMCP { return &WebMCP{p.page.mainFrame()} }

// WebMCP has the tools of the frame.
func (f *ChromiumFrame) WebMCP() *WebMCP { return &WebMCP{f.frame} }

// WebMCPTool is what a document says of a tool. Do not trust it more than the document.
type WebMCPTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"` // a JSON schema, nil without one

	ReadOnly         bool `json:"readOnly"`         // it changes nothing
	UntrustedContent bool `json:"untrustedContent"` // its answer has texts of other people
	Consequential    bool `json:"consequential"`    // such as a payment
}

var errNoWebMCP = fmt.Errorf("%w: the page has no WebMCP: start the browser with WithChromium(ChromiumOptions{Args: []string{\"--enable-features=WebMCP\"}}), and open a page of https or localhost", ErrUnsupported)

// Tools lists the tools of the document, by name.
func (w *WebMCP) Tools(ctx context.Context) (tools []WebMCPTool, err error) {
	err = w.frame.do(ctx, "list the WebMCP tools", "", nil, func(ctx context.Context) error {
		answer, err := w.ask(ctx, "", nil)
		if err == nil {
			tools = answer.Tools
			slices.SortFunc(tools, func(x, y WebMCPTool) int { return cmp.Compare(x.Name, y.Name) })
		}
		return err
	})
	return tools, err
}

// Call runs a tool and decodes its answer into out, which can be nil. A tool without an input
// takes nil. One that waits for the user, such as a form, ends with ctx.
//
//	var cart struct{ Total float64 }
//	err := page.Chromium().WebMCP().Call(ctx, "add_to_cart", map[string]any{"product": 7}, &cart)
func (w *WebMCP) Call(ctx context.Context, tool string, input, out any) error {
	return w.frame.do(ctx, "call the WebMCP tool", tool, nil, func(ctx context.Context) error {
		if input == nil {
			input = struct{}{}
		}
		if tool == "" {
			return fmt.Errorf("%w: the name of the tool is empty", ErrInvalid)
		}
		answer, err := w.ask(ctx, tool, input)
		if err != nil {
			return err
		}
		if answer.Missing {
			var names []string
			for _, t := range answer.Tools {
				names = append(names, t.Name)
			}
			slices.Sort(names)
			return fmt.Errorf("%w: the frame has no such tool. It has: %s", ErrInvalid, cmp.Or(strings.Join(names, ", "), "none"))
		}
		if out == nil || answer.Result == nil {
			return nil
		}
		return json.Unmarshal(answer.Result, out)
	})
}

type webMCPAnswer struct {
	Tools   []WebMCPTool    `json:"tools"`
	Missing bool            `json:"missing"`
	Result  json.RawMessage `json:"result"`
}

func (w *WebMCP) ask(ctx context.Context, tool string, input any) (*webMCPAnswer, error) {
	if w.frame.page.browser.name != Chromium {
		return nil, errOnlyChromium
	}
	var answer *webMCPAnswer
	if err := userError(w.frame.evalFunc(ctx, utilityWorld, injected.WebMCP(), &answer, tool, input)); err != nil {
		return nil, err
	}
	if answer == nil {
		return nil, errNoWebMCP
	}
	return answer, nil
}
