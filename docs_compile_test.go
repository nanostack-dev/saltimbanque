package saltimbanque

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/doc/comment"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// examplePrelude has the names that the examples of the guides and of the comments use without
// saying where they come from. In package saltimbanquetest, page and the like are of that package.
const examplePrelude = `package example

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque"
	"github.com/nanostack-dev/saltimbanque/saltimbanquetest"
	"github.com/nanostack-dev/saltimbanque/steps"
)

var (
	t                *testing.T
	p                *saltimbanquetest.Page
	server           *httptest.Server
	file             *os.File
	admin            *saltimbanque.StorageState
	cert, key, data  []byte
	want             []byte
	token, password  string
	page             *PKG.Page
	session          *PKG.CDPSession
	api              *PKG.APIContext
	answer           *PKG.APIResponse
	tracing          *PKG.Tracing
	chart, save, menu *PKG.Locator
)
`

// The two packages differ in what a program gives them.
const (
	programPrelude = `
var (
	ctx                 context.Context
	browser             *saltimbanque.Browser
	click, open         func(context.Context) error
	checkout, payByCard func(context.Context, *saltimbanque.Page) error
	resolve             func(string) (string, bool, error)
)
`
	testPrelude = `
var (
	open      func()
	payByCard func(*saltimbanquetest.Page)
)
`
)

// example is a piece of Go in a guide or in a comment.
type example struct {
	at, code string
	tester   bool // it is about package saltimbanquetest
}

// TestExamplesCompile reads the Go code of the guides and of the comments of all exported names, as
// somebody does who copies it.
func TestExamplesCompile(t *testing.T) {
	var all []example
	guides, err := filepath.Glob("docs/*.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range append(guides, "README.md") {
		text, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if filepath.Base(path) == "design.md" { // the plan from before
			continue
		}
		for _, m := range regexp.MustCompile("(?s)\n```go\n(.*?)```").FindAllSubmatchIndex(text, -1) {
			all = append(all, example{at: fmt.Sprintf("%s:%d", path, 2+bytes.Count(text[:m[0]], []byte("\n"))), code: string(text[m[2]:m[3]])})
		}
	}
	for _, dir := range []string{".", "steps", "saltimbanquetest"} {
		all = append(all, commentExamples(t, dir)...)
	}
	if len(all) < 100 {
		t.Fatalf("found %d examples", len(all))
	}
	imports := compiledPackages(t)
	for _, e := range all {
		if err := compileExample(imports, e); err != nil {
			t.Errorf("%s: %v\n%s", e.at, err, e.code)
		}
	}
	t.Logf("%d examples", len(all))
}

func commentExamples(t *testing.T, dir string) (all []example) {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		files := token.NewFileSet()
		file, err := parser.ParseFile(files, path, nil, parser.ParseComments)
		if err != nil {
			t.Fatal(err)
		}
		add := func(group *ast.CommentGroup) {
			if group == nil {
				return
			}
			var p comment.Parser
			for _, block := range p.Parse(group.Text()).Content {
				if code, ok := block.(*comment.Code); ok && isGo(code.Text) {
					all = append(all, example{files.Position(group.Pos()).String(), code.Text, dir == "saltimbanquetest"})
				}
			}
		}
		add(file.Doc)
		for _, d := range file.Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				if d.Name.IsExported() {
					add(d.Doc)
				}
			case *ast.GenDecl:
				add(d.Doc)
			}
		}
	}
	return all
}

// isGo tells code from the YAML and the commands in comments.
func isGo(text string) bool {
	return !regexp.MustCompile(`(?m)^(openssl |steps:|- )`).MatchString(text)
}

func compileExample(imports types.Importer, e example) error {
	prelude := strings.ReplaceAll(examplePrelude, "PKG.", "saltimbanque.") + programPrelude
	if e.tester {
		prelude = strings.ReplaceAll(examplePrelude, "PKG.", "saltimbanquetest.") + testPrelude
	}
	code := e.code
	if !regexp.MustCompile(`(?m)^func [A-Z]`).MatchString(code) {
		// The shorter examples leave out what everybody writes around them.
		code = "func _() error {\nvar err error\n{\n" + strings.ReplaceAll(code, "\t...\n", "") + "\n}\nreturn err\n}\n"
	}
	files := token.NewFileSet()
	file, err := parser.ParseFile(files, "example.go", prelude+code, parser.SkipObjectResolution)
	if err != nil {
		return err
	}
	var first error
	check := types.Config{Importer: imports, Error: func(err error) {
		if e, ok := err.(types.Error); ok && !e.Soft && first == nil { //nolint:errorlint // it is never wrapped
			first = err // a soft one is a name that nobody uses
		}
	}}
	_, _ = check.Check("example", files, []*ast.File{file}, nil)
	return first
}

// compiledPackages reads what the examples import from the cache of the go command.
func compiledPackages(t *testing.T) types.Importer {
	t.Helper()
	out, err := exec.Command("go", "list", "-export", "-deps", "-json=ImportPath,Export", "./steps", "./saltimbanquetest", "net/http/httptest").Output()
	if err != nil {
		t.Skip("no go command: ", err)
	}
	places := map[string]string{}
	for d := json.NewDecoder(bytes.NewReader(out)); ; {
		var p struct{ ImportPath, Export string }
		if err := d.Decode(&p); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		places[p.ImportPath] = p.Export
	}
	return importer.ForCompiler(token.NewFileSet(), "gc", func(path string) (io.ReadCloser, error) { return os.Open(places[path]) })
}
