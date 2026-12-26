package saltimbanque

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/nanostack-dev/saltimbanque/internal/injected"
)

// Tag is a script or a style sheet to add to a page. Set one of URL, Path and Content.
type Tag struct {
	URL     string // the page loads it, and a relative one starts from its address
	Path    string // a file of this machine
	Content string
	Type    string // of a script, such as "module"
}

// AddScriptTag adds a script to the page and waits until it has loaded. One with Content or
// Path has run by then, unless it is a module.
//
//	err := page.AddScriptTag(ctx, saltimbanque.Tag{Path: "testdata/helpers.js"})
//
// The content security policy of a page can forbid it: use BypassCSP. For a script that runs
// before those of the page, use AddInitScript.
func (p *Page) AddScriptTag(ctx context.Context, tag Tag) error {
	return p.mainFrame().AddScriptTag(ctx, tag)
}

// AddStyleTag adds a style sheet to the page and waits until it is in force.
//
//	err := page.AddStyleTag(ctx, saltimbanque.Tag{Content: ".chat { display: none }"})
func (p *Page) AddStyleTag(ctx context.Context, tag Tag) error {
	return p.mainFrame().AddStyleTag(ctx, tag)
}

// AddScriptTag is that of Page for the document of the frame.
func (f *Frame) AddScriptTag(ctx context.Context, tag Tag) error { return f.addTag(ctx, "script", tag) }

// AddStyleTag is that of Page for the document of the frame.
func (f *Frame) AddStyleTag(ctx context.Context, tag Tag) error { return f.addTag(ctx, "style", tag) }

func (f *Frame) addTag(ctx context.Context, name string, tag Tag) error {
	return f.do(ctx, "add a "+name+" tag", cmp.Or(tag.URL, tag.Path), nil, func(ctx context.Context) error {
		noScripts := f.page.config().page.NoJavaScript
		switch {
		case tag.count() != 1:
			return fmt.Errorf("%w: a Tag has one of URL, Path and Content, not %d of them", ErrInvalid, tag.count())
		case name == "style" && tag.Type != "":
			return fmt.Errorf("%w: only a script has a Type", ErrInvalid)
		case name == "script" && noScripts:
			return fmt.Errorf("%w: the option NoJavaScript keeps all scripts from running", ErrInvalid)
		}
		content := tag.Content
		if tag.Path != "" {
			text, err := os.ReadFile(tag.Path)
			if err != nil {
				return err
			}
			// The page can tell where an error comes from.
			comment := "\n//# sourceURL=%s"
			if name == "style" {
				comment = "\n/*# sourceURL=%s*/"
			}
			content = string(text) + fmt.Sprintf(comment, strings.NewReplacer("\n", "", "*/", "").Replace(tag.Path))
		}
		world := mainWorld
		if noScripts {
			world = utilityWorld // listeners of the page do not run
		}
		return userError(f.evalFunc(ctx, world, injected.Tag(), nil, name, tag.URL, content, tag.Type))
	})
}

func (t *Tag) count() int {
	n := 0
	for _, field := range []string{t.URL, t.Path, t.Content} {
		if field != "" {
			n++
		}
	}
	return n
}
