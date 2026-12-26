// Command site builds the web site of saltimbanque from the guides in docs, the templates and the
// static files. It is a module of its own, so that the library does not get what it needs.
//
//	cd site && go run . -out dist          # build
//	cd site && go run . -serve :8080       # build at each request, to work on it
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/yuin/goldmark"
	highlighting "github.com/yuin/goldmark-highlighting/v2"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"

	chroma "github.com/alecthomas/chroma/v2/formatters/html"
)

const repository = "https://github.com/nanostack-dev/saltimbanque"

// page is one guide. The order of pages is that of the menu.
type page struct {
	File, Slug, Menu, Group string
	Title                   string
	Body                    template.HTML
	Sections                []section
	Next                    *page
}

type section struct{ ID, Text string }

func guides() []*page {
	return []*page{
		{File: "start.md", Slug: "start", Menu: "Your first test", Group: "Start"},
		{File: "steps.md", Slug: "steps", Menu: "Tests in YAML", Group: "Write tests"},
		{File: "testing.md", Slug: "testing", Menu: "Tests in Go", Group: "Write tests"},
		{File: "recording.md", Slug: "recording", Menu: "Traces and videos", Group: "See what happened"},
		{File: "network.md", Slug: "network", Menu: "The network", Group: "Control the browser"},
		{File: "remote.md", Slug: "remote", Menu: "A browser elsewhere", Group: "Control the browser"},
		{File: "chromium.md", Slug: "chromium", Menu: "Only in Chromium", Group: "Control the browser"},
	}
}

func main() {
	root := flag.String("root", "..", "the repository")
	out := flag.String("out", "dist", "the directory to write")
	serve := flag.String("serve", "", "the address to serve the site at, instead of building it once")
	flag.Parse()
	if err := build(*root, *out); err != nil {
		log.Fatal(err)
	}
	if *serve == "" {
		return
	}
	files := http.FileServer(http.Dir(*out))
	var one sync.Mutex // a build removes what another request reads
	log.Printf("http://%s", *serve)
	log.Fatal(http.ListenAndServe(*serve, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { //nolint:gosec // for work on the site
		one.Lock()
		defer one.Unlock()
		if strings.HasSuffix(r.URL.Path, "/") {
			if err := build(*root, *out); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		files.ServeHTTP(w, r)
	})))
}

func build(root, out string) error {
	pages := guides()
	for i, p := range pages {
		if err := p.read(filepath.Join(root, "docs")); err != nil {
			return fmt.Errorf("%s: %w", p.File, err)
		}
		if i > 0 {
			pages[i-1].Next = p
		}
	}
	templates, err := template.ParseGlob(filepath.Join(root, "site", "templates", "*.html"))
	if err != nil {
		return err
	}
	if err := os.RemoveAll(out); err != nil {
		return err
	}
	for from, to := range map[string]string{
		filepath.Join(root, "site", "static"): out,
		filepath.Join(root, "assets", "logo"): filepath.Join(out, "logo"),
		filepath.Join(root, "schema"):         filepath.Join(out, "schema"),
	} {
		if err := os.CopyFS(to, os.DirFS(from)); err != nil {
			return err
		}
	}
	write := func(name, tmpl string, data any) error {
		var b bytes.Buffer
		if err := templates.ExecuteTemplate(&b, tmpl, data); err != nil {
			return err
		}
		file := filepath.Join(out, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			return err
		}
		return os.WriteFile(file, b.Bytes(), 0o644) //nolint:gosec // a web page
	}
	// Root leads from a page to the top of the site, which GitHub Pages serves below a path.
	if err := write("index.html", "home.html", map[string]any{"Root": "", "Pages": pages}); err != nil {
		return err
	}
	for _, p := range pages {
		if err := write("docs/"+p.Slug+"/index.html", "doc.html", map[string]any{"Root": "../../", "Pages": pages, "Page": p}); err != nil {
			return err
		}
	}
	// The menu entry "Docs" leads to the first guide.
	if err := write("docs/index.html", "moved.html", map[string]any{"To": pages[0].Slug + "/"}); err != nil {
		return err
	}
	return checkLinks(out)
}

func (p *page) read(dir string) error {
	source, err := os.ReadFile(filepath.Join(dir, p.File))
	if err != nil {
		return err
	}
	md := goldmark.New(
		goldmark.WithExtensions(extension.GFM, highlighting.NewHighlighting(highlighting.WithFormatOptions(chroma.WithClasses(true)))),
		goldmark.WithParserOptions(parser.WithAutoHeadingID()),
	)
	doc := md.Parser().Parse(text.NewReader(source))
	var title ast.Node
	err = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n := n.(type) {
		case *ast.Heading:
			if n.Level == 1 {
				p.Title, title = plain(n, source), n
			}
			if n.Level == 2 {
				id, _ := n.AttributeString("id")
				raw, _ := id.([]byte)
				p.Sections = append(p.Sections, section{ID: string(raw), Text: plain(n, source)})
			}
		case *ast.Link:
			n.Destination = []byte(webLink(string(n.Destination)))
		}
		return ast.WalkContinue, nil
	})
	if err != nil {
		return err
	}
	if title == nil {
		return errors.New("no title")
	}
	title.Parent().RemoveChild(title.Parent(), title) // the template writes it
	var b bytes.Buffer
	if err := md.Renderer().Render(&b, source, doc); err != nil {
		return err
	}
	// A wide table scrolls by itself, not the page.
	body := strings.NewReplacer("<table>", `<div class="table" tabindex="0"><table>`, "</table>", "</table></div>").Replace(b.String())
	p.Body = template.HTML(body) //nolint:gosec // from our own guides
	return nil
}

// plain returns the text of a heading.
func plain(n ast.Node, source []byte) string {
	var b strings.Builder
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		if t, ok := c.(*ast.Text); ok {
			b.Write(t.Segment.Value(source))
		} else {
			b.WriteString(plain(c, source))
		}
	}
	return b.String()
}

// webLink turns a link between files of the repository into one of the site, or of GitHub.
func webLink(to string) string {
	if strings.Contains(to, "://") || strings.HasPrefix(to, "#") || strings.HasPrefix(to, "mailto:") {
		return to
	}
	file, anchor, found := strings.Cut(to, "#")
	if found {
		anchor = "#" + anchor
	}
	for _, p := range guides() {
		if file == p.File {
			return "../" + p.Slug + "/" + anchor
		}
	}
	return repository + "/blob/main/" + path.Join("docs", file) + anchor
}

var (
	links = regexp.MustCompile(`(?:href|src)="([^"]*)"`)
	ids   = regexp.MustCompile(`\bid="([^"]*)"`)
)

// checkLinks fails when a link inside the site leads nowhere.
func checkLinks(out string) error {
	texts := map[string]string{}
	err := filepath.WalkDir(out, func(file string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(file) != ".html" {
			return err
		}
		raw, err := os.ReadFile(file)
		texts[file] = string(raw)
		return err
	})
	if err != nil {
		return err
	}
	var wrong []error
	for file, content := range texts {
		for _, m := range links.FindAllStringSubmatch(content, -1) {
			to, anchor, _ := strings.Cut(template.HTMLEscapeString(m[1]), "#")
			if strings.Contains(to, ":") {
				continue
			}
			target := file
			if to != "" {
				target = filepath.Join(filepath.Dir(file), filepath.FromSlash(to))
			}
			if info, err := os.Stat(target); err != nil {
				wrong = append(wrong, fmt.Errorf("%s: nothing at %s", file, m[1]))
				continue
			} else if info.IsDir() {
				target = filepath.Join(target, "index.html")
			}
			if anchor == "" {
				continue
			}
			known := false
			for _, id := range ids.FindAllStringSubmatch(texts[target], -1) {
				known = known || id[1] == anchor
			}
			if !known {
				wrong = append(wrong, fmt.Errorf("%s: no part %s", file, m[1]))
			}
		}
	}
	return errors.Join(wrong...)
}
