package saltimbanque

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

func snapshotForAI(t *testing.T, p *Page) string {
	t.Helper()
	snapshot, err := p.AriaSnapshot(testContext(t), AriaForAI())
	if err != nil {
		t.Fatal(err)
	}
	return snapshot
}

func TestAriaRefsAcrossSites(t *testing.T) {
	t.Parallel()
	srv := startServer(t)
	srv.Handle("/a.html", testserver.Route{Body: `<button>In a</button>`})
	srv.Handle("/b.html", testserver.Route{Body: `<button onclick="this.textContent = 'Clicked b'">In b</button>`})
	p := isolatedPage(t, BaseURL(srv.Prefix))
	openAt(t, p, "/a.html")
	content(t, p, `<iframe src="`+srv.Cross+`/a.html"></iframe><iframe src="/b.html"></iframe>`)
	ctx := testContext(t)
	for ref, text := range map[string]string{"f1e2": "In a", "f2e2": "In b"} {
		if snapshot := snapshotForAI(t, p); !strings.Contains(snapshot, `button "`+text+`" [ref=`+ref+`]`) {
			t.Errorf("no %s: %s", ref, snapshot)
		}
		do(t, Expect(p.GetByRef(ref)).ToHaveText(ctx, text))
	}

	// The document of the frame goes away, and its refs with it, also after another snapshot.
	script[any](t, p, `document.querySelector('iframe').src = '`+srv.Cross+`/b.html'`)
	do(t, Expect(p.FrameLocator("iframe >> nth=0").Locator("button")).ToHaveText(ctx, "In b"))
	failsWith(t, p.GetByRef("f1e2").Click(ctx), ErrNotFound, `getByRef("f1e2"): f1e2 is not in the last snapshot of its frame: take a new one with AriaForAI`)
	if snapshot := snapshotForAI(t, p); !strings.Contains(snapshot, `button "In b" [ref=f3e2]`) {
		t.Error(snapshot)
	}
	failsWith(t, p.GetByRef("f1e2").Click(ctx), ErrNotFound)
	do(t, p.GetByRef("f3e2").Click(ctx))
	do(t, Expect(p.GetByRef("f3e2")).ToHaveText(ctx, "Clicked b"))
	do(t, Expect(p.GetByRef("f2e2")).ToHaveText(ctx, "In b"))
	do(t, Expect(p.GetByRef("e99")).ToBeHidden(ctx))
}

// Snapshots at the same time must not give two documents the same number.
func TestAriaRefsAreUnique(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	const count = 5
	content(t, p, strings.Repeat(`<iframe srcdoc="<button>x</button>"></iframe>`, count))
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if _, err := p.AriaSnapshot(testContext(t), AriaForAI()); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	var tree []struct {
		Children []struct {
			Children []struct{ Ref string }
		}
	}
	data, err := p.AriaTree(testContext(t), AriaForAI())
	if err != nil || json.Unmarshal(data, &tree) != nil {
		t.Fatal(string(data), err)
	}
	refs := map[string]bool{}
	for _, frame := range tree[0].Children {
		refs[frame.Children[0].Ref] = true
	}
	if len(refs) != count {
		t.Errorf("%s", data)
	}
}

func TestAriaOfAHungIframe(t *testing.T) {
	t.Parallel()
	srv := startServer(t)
	srv.Handle("/hang.html", testserver.Route{Body: `<button>Hung</button><script>onmessage = () => { for (;;); }</script>`})
	p := isolatedPage(t, BaseURL(srv.Prefix))
	openAt(t, p, "/empty.html")
	content(t, p, `<iframe src="`+srv.Cross+`/hang.html"></iframe><iframe srcdoc="<button>Fine</button>"></iframe>`)
	script[any](t, p, `frames[0].postMessage('', '*')`)
	snapshot := snapshotForAI(t, p)
	if strings.Contains(snapshot, "Hung") || !strings.Contains(snapshot, `button "Fine"`) || !strings.Contains(snapshot, "- iframe [ref=e2]\n") {
		t.Error(snapshot)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	if snapshot, err := p.AriaSnapshot(ctx, AriaForAI()); err == nil || snapshot != "" {
		t.Errorf("%q, %v", snapshot, err)
	}
}

func TestAriaMistakes(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	content(t, p, `<button>a</button>`)
	ctx := testContext(t)
	_, err := p.AriaSnapshot(ctx, AriaDepth(0))
	failsWith(t, err, ErrInvalid, "AriaDepth takes 1 or more, not 0")
	for _, ref := range []string{"", "e0", "2", "[ref=e2]", "e2 >> css=a", "f0e1", "fe1"} {
		failsWith(t, p.GetByRef(ref).Click(ctx), ErrInvalid, "is not a ref")
	}
	tree, err := p.Locator("i").AriaTree(within(t, time.Second))
	failsWith(t, err, ErrNotFound, "i")
	if tree != nil {
		t.Errorf("%s", tree)
	}
	failsWith(t, p.GetByRef("e2").Locator("b").Click(within(t, time.Second)), ErrNotFound, `getByRef("e2").locator("b")`)
	content(t, p, ``)
	if data, err := p.AriaTree(ctx); err != nil || string(data) != "[]" {
		t.Errorf("%s, %v", data, err)
	}
}
