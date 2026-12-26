package saltimbanque

import (
	"testing"
)

func TestWebMCP(t *testing.T) {
	srv, ctx := startServer(t), testContext(t)
	b := launchBrowser(t, WithChromium(ChromiumOptions{Args: []string{"--enable-features=WebMCP"}}))
	p := pageOf(t, b)
	_, err := p.Goto(ctx, srv.Prefix+"/empty.html")
	do(t, err)
	do(t, p.Evaluate(ctx, `() => {
		const register = tool => (document.modelContext || navigator.modelContext).registerTool(tool);
		register({ name: 'pay', description: 'Pays', annotations: { consequentialHint: true, untrustedContentHint: true },
			inputSchema: { type: 'object' }, async execute(input) { return { total: input.price * 2, text: input.text }; } });
		register({ name: 'read', description: 'Reads', annotations: { readOnlyHint: true }, async execute() { return 'plain text'; } });
	}`, nil))
	tools, err := p.Chromium().WebMCP().Tools(ctx)
	do(t, err)
	if len(tools) != 2 {
		t.Fatalf("%+v", tools)
	}
	pay, read := tools[0], tools[1]
	equal(t, "schema", string(pay.InputSchema), `{"type":"object"}`)
	if pay.Name != "pay" || pay.ReadOnly || !pay.UntrustedContent || !pay.Consequential || read.Name != "read" || !read.ReadOnly || read.InputSchema != nil {
		t.Errorf("%+v", tools)
	}
	var paid struct {
		Total float64
		Text  string
	}
	do(t, p.MainFrame().Chromium().WebMCP().Call(ctx, "pay", map[string]any{"price": 21, "text": "é\"</script>"}, &paid))
	if paid.Total != 42 || paid.Text != "é\"</script>" {
		t.Errorf("%+v", paid)
	}
	var text string
	do(t, p.Chromium().WebMCP().Call(ctx, "read", nil, &text))
	equal(t, "text", text, "plain text")
	do(t, p.Chromium().WebMCP().Call(ctx, "read", nil, nil))
	errorHas(t, p.Chromium().WebMCP().Call(ctx, "read", nil, &paid), "read")
	failsWith(t, p.Chromium().WebMCP().Call(ctx, "", nil, nil), ErrInvalid, "empty")
	failsWith(t, p.Chromium().WebMCP().Call(ctx, "none", nil, nil), ErrInvalid, "pay, read")

	_, err = pageOf(t, launchBrowser(t)).Chromium().WebMCP().Tools(ctx)
	failsWith(t, err, ErrUnsupported, "--enable-features=WebMCP")
}
