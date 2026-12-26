package saltimbanque

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// commonFiles calls fn for each Go file that is written once for all browsers.
func commonFiles(t *testing.T, fn func(path string, files *token.FileSet, file *ast.File)) {
	t.Helper()
	count := 0
	for _, dir := range []string{".", "steps", "saltimbanquetest", "cmd/saltimbanque"} {
		paths, err := filepath.Glob(filepath.Join(filepath.FromSlash(dir), "*.go"))
		if err != nil || len(paths) == 0 {
			t.Fatalf("%s: %d files, %v", dir, len(paths), err)
		}
		for _, path := range paths {
			files := token.NewFileSet()
			file, err := parser.ParseFile(files, path, nil, parser.ParseComments)
			if err != nil {
				t.Fatal(err)
			}
			count++
			fn(filepath.ToSlash(path), files, file)
		}
	}
	t.Logf("%d files", count)
}

// texts calls fn for each text in quotes.
func texts(file *ast.File, fn func(at token.Pos, text string)) {
	ast.Inspect(file, func(n ast.Node) bool {
		if l, ok := n.(*ast.BasicLit); ok && l.Kind == token.STRING {
			if text, err := strconv.Unquote(l.Value); err == nil {
				fn(l.Pos(), text)
			}
		}
		return true
	})
}

// Only drivers.go picks a browser. Every other file, tests included, speaks to
// internal/driver, and names no command of a protocol. The debug log is the exception: tests
// may look for a name in it.
func TestOnlyDriversKnowsTheBrowser(t *testing.T) {
	command := regexp.MustCompile(`^[A-Z][A-Za-z]+\.[a-z][A-Za-z]+$`)
	commonFiles(t, func(path string, files *token.FileSet, file *ast.File) {
		for _, i := range file.Imports {
			if strings.Contains(i.Path.Value, "/internal/chromium") && path != "drivers.go" {
				t.Errorf("%s imports %s: use internal/driver", path, i.Path.Value)
			}
		}
		if strings.HasSuffix(path, "_test.go") {
			return
		}
		texts(file, func(at token.Pos, text string) {
			if command.MatchString(text) {
				t.Errorf("%s: %q is a command of a protocol: it belongs in internal/chromium", files.Position(at), text)
			}
		})
	})
}

// browserNames finds what is true for one browser only. The names of our own API and of the
// variable are no such words.
var (
	browserNames = regexp.MustCompile(`(?i)chrom(e|ium)|\bcdp\b|devtools`)
	ownNames     = regexp.MustCompile(`chromium\.md|WithChromium|ConnectChromium|Chromium(?:Options|Browser|Context|Page|Frame|Trace|Connect)|Chromium\(\)|Chromium gives access to what only Chromium has|SALTIMBANQUE_CHROMIUM`)
)

// A text that names the others too is a list of browsers.
func namesBrowser(text string) bool {
	return !strings.Contains(strings.ToLower(text), "firefox") && browserNames.MatchString(ownNames.ReplaceAllString(text, ""))
}

// What people read says "the browser", so that it stays true with a second one.
func TestNoBrowserInCommonText(t *testing.T) {
	exceptions := map[string]string{
		"chromium.go":          "holds what only Chromium has, with chromium_*.go",
		"drivers.go":           "names the browsers that there are",
		"engine_navigation.go": "chrome: is a scheme of addresses, which it refuses",
		"steps/address.go":     "chrome: is a scheme of addresses",
		"steps/words.go":       "holds the words of other tools",
		"launch_unix.go":       "finds a helper of Chromium by the name of its process",
		"docs/design.md":       "is the dated plan of the first version",
	}
	used := map[string]bool{}
	complain := func(path, at, text string) {
		if strings.HasPrefix(path, "chromium_") {
			path = "chromium.go"
		}
		if exceptions[path] == "" {
			t.Errorf("%s names one browser: %q", at, text)
		}
		used[path] = true
	}
	commonFiles(t, func(path string, files *token.FileSet, file *ast.File) {
		if strings.HasSuffix(path, "_test.go") {
			return
		}
		texts(file, func(at token.Pos, text string) {
			if namesBrowser(text) && !strings.Contains(text, "/internal/chromium") {
				complain(path, files.Position(at).String(), text)
			}
		})
		for _, c := range exportedComments(file) {
			if namesBrowser(c.Text()) {
				complain(path, files.Position(c.Pos()).String(), c.Text())
			}
		}
	})
	documents, err := filepath.Glob("docs/*.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range append(documents, "README.md") {
		text, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		special := false // a section whose title names the browser
		number := 0
		for line := range strings.Lines(string(text)) {
			number++
			if strings.HasPrefix(line, "## ") {
				special = namesBrowser(line)
			}
			if !special && namesBrowser(line) {
				complain(filepath.ToSlash(path), path+":"+strconv.Itoa(number), line)
			}
		}
	}
	for path := range exceptions {
		if !used[path] {
			t.Errorf("%s needs no exception", path)
		}
	}
}

// exportedComments returns the comments that the documentation shows.
func exportedComments(file *ast.File) []*ast.CommentGroup {
	list := []*ast.CommentGroup{file.Doc}
	fields := func(f *ast.FieldList) {
		for _, field := range f.List {
			if slices.ContainsFunc(field.Names, (*ast.Ident).IsExported) {
				list = append(list, field.Doc, field.Comment)
			}
		}
	}
	for _, d := range file.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			if d.Name.IsExported() {
				list = append(list, d.Doc)
			}
		case *ast.GenDecl:
			for _, s := range d.Specs {
				switch s := s.(type) {
				case *ast.TypeSpec:
					if !s.Name.IsExported() {
						continue
					}
					list = append(list, d.Doc, s.Doc, s.Comment)
					switch inner := s.Type.(type) {
					case *ast.StructType:
						fields(inner.Fields)
					case *ast.InterfaceType:
						fields(inner.Methods)
					}
				case *ast.ValueSpec:
					if slices.ContainsFunc(s.Names, (*ast.Ident).IsExported) {
						list = append(list, d.Doc, s.Doc, s.Comment)
					}
				}
			}
		}
	}
	return slices.DeleteFunc(list, func(c *ast.CommentGroup) bool { return c == nil })
}
