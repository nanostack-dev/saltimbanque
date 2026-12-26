// Command gen writes the wrappers of package saltimbanquetest from the source of package
// saltimbanque: the same methods, without the context and the error.
//
//   - A type gets a wrapper with the same name when its comment ends with the line
//     //saltimbanquetest:wrap, or "//saltimbanquetest:wrap nil" when a method can return
//     nil in its place. A type with fields that tests read stays as it is, and so does a
//     function that can fail outside a test too: the line //saltimbanquetest:plain says so.
//   - The context and the error go away, in methods and in the functions that they take.
//   - A pointer to a type with a wrapper becomes the wrapper, inside those functions too.
//     Options, structs and any stay as they are.
//   - A function that takes a context and returns only an error is an action: the method
//     runs it on the goroutine of the test. Every other function is called by the page,
//     so it goes through scope.elsewhere.
package main

import (
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"go/types"
	"log"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// byHand lists what package saltimbanquetest does in its own way.
var byHand = map[string]bool{
	"Browser":        true,
	"Expect":         true,
	"ExpectPage":     true,
	"ExpectResponse": true,
	"Launch":         true,
	"Next":           true,
	"wrapPage":       true, // it notes the page of the scope

	"BrowserContext.RouteFromHAR": true,
	"Page.RouteFromHAR":           true,
	"Tracing.Start":               true, // it takes the place of Config.Trace

	// They compare with a file.
	"Expectation.ToHaveScreenshot":     true,
	"PageExpectation.ToHaveScreenshot": true,

	"Locator.Within": true, // it takes one of two wrappers
}

func main() {
	log.SetFlags(0)
	code, test, err := generate("..")
	if err == nil {
		err = errors.Join(os.WriteFile("wrappers.go", code, 0o644), os.WriteFile("wrapped_test.go", test, 0o644))
	}
	if err != nil {
		log.Fatal(err)
	}
}

// generate reads the package in dir. It returns the wrappers, and for their test a table of
// the types that have one.
func generate(dir string) (code, test []byte, err error) {
	g := &generator{
		receivers: map[string]string{}, canBeNil: map[string]bool{}, plain: map[string]bool{}, funcTypes: map[string]*ast.FuncType{},
		imports: map[string]bool{library: true}, paths: map[string]string{},
	}
	funcs, err := g.read(dir)
	if err != nil {
		return nil, nil, err
	}
	table := &generator{imports: map[string]bool{library: true, "reflect": true}}
	table.printf("\nvar wrapped = map[reflect.Type]reflect.Type{\n")
	for _, name := range slices.Sorted(maps.Keys(g.receivers)) {
		g.declare(name)
		table.printf("reflect.TypeFor[*saltimbanque.%s](): reflect.TypeFor[*%s](),\n", name, name)
	}
	table.printf("}\n")
	for _, f := range funcs {
		if err := g.wrap(f); err != nil {
			return nil, nil, fmt.Errorf("%s: %w", strings.TrimPrefix(receiver(f)+"."+f.Name.Name, "."), err)
		}
	}
	if code, err = g.file(); err != nil {
		return nil, nil, err
	}
	test, err = table.file()
	return code, test, err
}

func (g *generator) declare(name string) {
	self := g.receivers[name]
	g.printf("\n// %s is a saltimbanque.%s whose methods end the test when they fail.\ntype %s struct {\n\ts   *scope\n\traw *saltimbanque.%s\n}\n", name, name, name, name)
	g.printf("\n// Unwrap returns the %s of package saltimbanque.\nfunc (%s *%s) Unwrap() *saltimbanque.%s { return %s.raw }\n", name, self, name, name, self)
	if g.canBeNil[name] && !byHand["wrap"+name] {
		g.printf("\nfunc (s *scope) wrap%s(raw *saltimbanque.%s) *%s {\nif raw == nil {\nreturn nil\n}\nreturn &%s{s, raw}\n}\n", name, name, name, name)
	}
}

const library = "github.com/nanostack-dev/saltimbanque"

type generator struct {
	receivers map[string]string        // the types that get a wrapper, with the name of their receiver
	canBeNil  map[string]bool          // those that a method can leave out: a nil one must not get a wrapper
	plain     map[string]bool          // those that say that they need none
	funcTypes map[string]*ast.FuncType // named types such as DialFunc
	body      bytes.Buffer
	imports   map[string]bool   // paths that the wrappers need
	paths     map[string]string // of all imports of the package, by name
}

// read returns the exported functions and methods, by receiver and name.
func (g *generator) read(dir string) ([]*ast.FuncDecl, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		return nil, err
	}
	var found []*ast.FuncDecl
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		for _, i := range file.Imports {
			if p, err := strconv.Unquote(i.Path.Value); err == nil {
				g.paths[path.Base(p)] = p
			}
		}
		for _, d := range file.Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				if isPlain(d) {
					continue
				}
				if owner := receiver(d); d.Name.IsExported() && (owner == "" || ast.IsExported(owner)) {
					found = append(found, d)
				}
			case *ast.GenDecl:
				for _, s := range d.Specs {
					if s, ok := s.(*ast.TypeSpec); ok {
						g.readType(s, d.Doc)
					}
				}
			}
		}
	}
	if len(found) == 0 {
		return nil, fmt.Errorf("no exported functions in %s", dir)
	}
	for _, f := range found {
		if name := receiver(f); g.receivers[name] == marked {
			g.receivers[name] = f.Recv.List[0].Names[0].Name
		}
	}
	slices.SortFunc(found, func(a, b *ast.FuncDecl) int {
		return strings.Compare(receiver(a)+"."+a.Name.Name, receiver(b)+"."+b.Name.Name)
	})
	return found, nil
}

const directive = "//saltimbanquetest:"

func isPlain(f *ast.FuncDecl) bool {
	return f.Doc != nil && slices.ContainsFunc(f.Doc.List, func(c *ast.Comment) bool { return c.Text == directive+"plain" })
}

// marked stands for a receiver until a method tells its name.
const marked = "?"

func (g *generator) readType(s *ast.TypeSpec, group *ast.CommentGroup) {
	name := s.Name.Name
	if f, ok := s.Type.(*ast.FuncType); ok {
		g.funcTypes[name] = f
	}
	for _, doc := range []*ast.CommentGroup{group, s.Doc} {
		if doc == nil {
			continue
		}
		for _, line := range doc.List {
			switch line.Text {
			case directive + "wrap nil":
				g.canBeNil[name] = true
				g.receivers[name] = marked
			case directive + "wrap":
				g.receivers[name] = marked
			case directive + "plain":
				g.plain[name] = true
			}
		}
	}
}

func receiver(f *ast.FuncDecl) string {
	if f.Recv == nil {
		return ""
	}
	typ := f.Recv.List[0].Type
	if s, ok := typ.(*ast.StarExpr); ok {
		typ = s.X
	}
	return types.ExprString(typ)
}

func (g *generator) printf(form string, args ...any) { fmt.Fprintf(&g.body, form, args...) }

func (g *generator) file() ([]byte, error) {
	var out bytes.Buffer
	out.WriteString("// Code generated by internal/gen from package saltimbanque. DO NOT EDIT.\n\npackage saltimbanquetest\n\nimport (\n")
	for _, standard := range []bool{true, false} {
		for _, p := range slices.Sorted(maps.Keys(g.imports)) {
			if strings.Contains(p, ".") != standard {
				fmt.Fprintf(&out, "%q\n", p)
			}
		}
		out.WriteString("\n")
	}
	out.WriteString(")\n")
	out.Write(g.body.Bytes())
	return format.Source(out.Bytes())
}

type param struct {
	name string
	typ  ast.Expr
}

func (p param) is(typ string) bool { return types.ExprString(p.typ) == typ }

func flatten(list *ast.FieldList) []param {
	var out []param
	if list == nil {
		return nil
	}
	for _, field := range list.List {
		if len(field.Names) == 0 {
			out = append(out, param{"", field.Type})
		}
		for _, n := range field.Names {
			out = append(out, param{n.Name, field.Type})
		}
	}
	return out
}

// shape is the type of a function without its context and its error.
type shape struct {
	params, results      []param
	hasContext, hasError bool
}

func shapeOf(f *ast.FuncType) shape {
	s := shape{params: flatten(f.Params), results: flatten(f.Results)}
	if s.hasContext = len(s.params) > 0 && s.params[0].is("context.Context"); s.hasContext {
		s.params = s.params[1:]
	}
	if last := len(s.results) - 1; last >= 0 && s.results[last].is("error") {
		s.results, s.hasError = s.results[:last], true
	}
	return s
}

// isAction reports whether the method itself runs a function of this shape.
func (s shape) isAction() bool {
	return s.hasContext && s.hasError && len(s.params) == 0 && len(s.results) == 0
}

func (g *generator) wrap(f *ast.FuncDecl) error {
	owner, s := receiver(f), shapeOf(f.Type)
	self, wrapped := g.receivers[owner]
	switch {
	case byHand[owner], byHand[owner+"."+f.Name.Name], owner == "" && byHand[f.Name.Name]:
		return nil
	case owner == "" && !s.hasContext && !s.hasError:
		return g.option(f, s)
	case !wrapped && !s.hasContext && !s.hasError, g.plain[owner]:
		return nil // used as it is
	case !wrapped:
		return errors.New("takes a context or can fail, but its type has no wrapper: end the comment of the type with //saltimbanquetest:wrap")
	}

	signature, args, err := g.params(self+".s", s.params)
	if err != nil {
		return err
	}
	if s.hasContext {
		args = append([]string{"ctx"}, args...)
	}
	call := fmt.Sprintf("%s.raw.%s(%s)", self, f.Name.Name, strings.Join(args, ", "))
	g.comment(f)
	g.printf("func (%s *%s) %s(%s) %s {\n", self, owner, f.Name.Name, signature, g.results(s.results))
	if s.hasContext || s.hasError {
		g.printf("%s.s.Helper()\n", self)
	}
	if s.hasContext {
		g.printf("ctx, cancel := %s.s.call()\ndefer cancel()\n", self)
	}
	values, returns := make([]string, len(s.results)), make([]string, len(s.results))
	for i, r := range s.results {
		values[i] = fmt.Sprintf("v%d", i)
		returns[i] = g.wrapValue(self+".s", values[i], r.typ)
	}
	switch {
	case s.hasError:
		g.printf("%s := %s\n%s.s.check(err)\n", strings.Join(append(values, "err"), ", "), call, self)
	case len(values) > 0:
		g.printf("%s := %s\n", strings.Join(values, ", "), call)
	default:
		g.printf("%s\n", call)
	}
	if len(values) > 0 {
		g.printf("return %s\n", strings.Join(returns, ", "))
	}
	g.printf("}\n")
	return nil
}

// option wraps a function such as Has, which takes a Locator and returns an option.
func (g *generator) option(f *ast.FuncDecl, s shape) error {
	if !slices.ContainsFunc(s.params, func(p param) bool { return g.wrapperOf(element(p.typ)) != "" }) {
		return nil
	}
	if len(s.results) != 1 {
		return errors.New("takes a Locator, but does not return one value")
	}
	signature, args, err := g.params("", s.params)
	if err != nil {
		return err
	}
	g.comment(f)
	g.printf("func %s(%s) %s { return saltimbanque.%s(%s) }\n", f.Name.Name, signature, g.results(s.results), f.Name.Name, strings.Join(args, ", "))
	return nil
}

func (g *generator) comment(f *ast.FuncDecl) {
	g.printf("\n")
	if f.Doc == nil {
		owner := receiver(f)
		if owner != "" {
			owner += "."
		}
		g.printf("// %s calls saltimbanque.%s%s.\n", f.Name.Name, owner, f.Name.Name)
		return
	}
	for _, line := range g.lines(f.Doc) {
		g.printf("%s\n", line)
	}
}

// params returns the parameters of the wrapper and the arguments that it passes on.
func (g *generator) params(scope string, params []param) (string, []string, error) {
	signature, args := make([]string, len(params)), make([]string, len(params))
	for i, p := range params {
		arg, err := g.unwrapValue(scope, p)
		if err != nil {
			return "", nil, err
		}
		signature[i], args[i] = p.name+" "+g.write(p.typ), arg
	}
	return strings.Join(signature, ", "), args, nil
}

func (g *generator) results(results []param) string {
	list := make([]string, len(results))
	for i, r := range results {
		list[i] = g.write(r.typ)
	}
	if len(list) == 1 {
		return list[0]
	}
	return "(" + strings.Join(list, ", ") + ")"
}

// element returns T for []T and ...T.
func element(typ ast.Expr) ast.Expr {
	switch t := typ.(type) {
	case *ast.ArrayType:
		return t.Elt
	case *ast.Ellipsis:
		return t.Elt
	}
	return typ
}

// wrapperOf returns the name of T for *T when T has a wrapper.
func (g *generator) wrapperOf(typ ast.Expr) string {
	if s, ok := typ.(*ast.StarExpr); ok {
		if n, ok := s.X.(*ast.Ident); ok && g.receivers[n.Name] != "" {
			return n.Name
		}
	}
	return ""
}

// function returns the type of a parameter that is a function to wrap. A named one is
// used as it is when nothing in it changes.
func (g *generator) function(typ ast.Expr) *ast.FuncType {
	if f, ok := typ.(*ast.FuncType); ok {
		return f
	}
	if n, ok := typ.(*ast.Ident); ok {
		if f := g.funcTypes[n.Name]; f != nil && g.write(f) != g.qualify(f) {
			return f
		}
	}
	return nil
}

// write returns a type of package saltimbanque as the test package has it.
func (g *generator) write(typ ast.Expr) string {
	if name := g.wrapperOf(typ); name != "" {
		return "*" + name
	}
	switch t := typ.(type) {
	case *ast.ArrayType:
		if t.Len == nil {
			return "[]" + g.write(t.Elt)
		}
	case *ast.MapType:
		return "map[" + g.write(t.Key) + "]" + g.write(t.Value)
	case *ast.Ellipsis:
		return "..." + g.write(t.Elt)
	case *ast.FuncType:
		s := shapeOf(t)
		list := make([]string, len(s.params))
		for i, p := range s.params {
			list[i] = strings.TrimSpace(p.name + " " + g.write(p.typ))
		}
		text := "func(" + strings.Join(list, ", ") + ")"
		if len(s.results) > 0 {
			text += " " + g.results(s.results)
		}
		return text
	}
	if f := g.function(typ); f != nil {
		return g.write(f)
	}
	return g.qualify(typ)
}

// qualify writes a type of package saltimbanque as another package sees it.
func (g *generator) qualify(typ ast.Expr) string {
	if e, ok := typ.(*ast.Ellipsis); ok {
		return "..." + g.qualify(e.Elt)
	}
	copied, err := parser.ParseExpr(types.ExprString(typ))
	if err != nil {
		panic(err) // it was printed by package types
	}
	fields := map[*ast.Ident]bool{} // names of parameters
	ast.Inspect(copied, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.Field:
			for _, name := range n.Names {
				fields[name] = true
			}
		case *ast.SelectorExpr:
			g.imports[g.paths[n.X.(*ast.Ident).Name]] = true
			return false
		case *ast.Ident:
			if n.IsExported() && !fields[n] {
				n.Name = "saltimbanque." + n.Name
			}
		}
		return true
	})
	return types.ExprString(copied)
}

// wrapValue turns a value of package saltimbanque into one of the test package.
func (g *generator) wrapValue(scope, value string, typ ast.Expr) string {
	one := func(name, value string) string {
		if g.canBeNil[name] {
			return fmt.Sprintf("%s.wrap%s(%s)", scope, name, value)
		}
		return fmt.Sprintf("&%s{%s, %s}", name, scope, value)
	}
	if name := g.wrapperOf(typ); name != "" {
		return one(name, value)
	}
	wrap := "wrapAll"
	if m, ok := typ.(*ast.MapType); ok {
		wrap, typ = "wrapMap", m.Value
	}
	if name := g.wrapperOf(element(typ)); name != "" {
		return fmt.Sprintf("%s(%s, func(raw *saltimbanque.%s) *%s { return %s })", wrap, value, name, name, one(name, "raw"))
	}
	return value
}

// unwrapValue turns a parameter of a wrapper into an argument for package saltimbanque.
func (g *generator) unwrapValue(scope string, p param) (string, error) {
	if g.wrapperOf(p.typ) != "" {
		return p.name + ".raw", nil
	}
	_, variadic := p.typ.(*ast.Ellipsis)
	value := p.name
	if g.wrapperOf(element(p.typ)) != "" {
		value = "unwrapAll(" + value + ")"
	} else if f := g.function(p.typ); f != nil {
		return g.callback(scope, p.name, f)
	}
	if variadic {
		value += "..."
	}
	return value, nil
}

// callback returns a function for package saltimbanque that calls one of the test.
func (g *generator) callback(scope, name string, f *ast.FuncType) (string, error) {
	s := shapeOf(f)
	if s.isAction() {
		g.imports["context"] = true
		return "func(context.Context) error { " + name + "(); return nil }", nil
	}
	if scope == "" {
		return "", errors.New("an option with a function has no page to fail on: write it by hand")
	}
	var in, args, results, values []string
	var prepare string
	inner := scope
	if s.hasContext {
		g.imports["context"] = true
		in = append(in, "ctx context.Context")
		inner, prepare = "s", "s := "+scope+".within(ctx)\n"
	}
	for i, p := range s.params {
		value := fmt.Sprintf("v%d", i)
		in = append(in, value+" "+g.qualify(p.typ))
		args = append(args, g.wrapValue(inner, value, p.typ))
	}
	for i, r := range s.results {
		if g.write(r.typ) != g.qualify(r.typ) {
			return "", fmt.Errorf("%s returns %s, which the generator cannot unwrap", name, g.write(r.typ))
		}
		value := fmt.Sprintf("r%d", i)
		results, values = append(results, value+" "+g.qualify(r.typ)), append(values, value)
	}
	call := fmt.Sprintf("%s(%s)", name, strings.Join(args, ", "))
	if len(values) > 0 {
		call = strings.Join(values, ", ") + " = " + call
	}
	call = fmt.Sprintf("%s.elsewhere(func() { %s })", inner, call)
	switch {
	case s.hasError && len(values) > 0:
		call = "err = " + call + "\nreturn " + strings.Join(values, ", ") + ", err"
	case s.hasError:
		call = "return " + call
	case len(values) > 0:
		call = "_ = " + call + "\nreturn " + strings.Join(values, ", ")
	default:
		call = "_ = " + call
	}
	if s.hasError {
		results = append(results, "err error")
	}
	out := ""
	if len(results) > 0 {
		out = " (" + strings.Join(results, ", ") + ")"
	}
	return fmt.Sprintf("orNil(%s == nil, func(%s)%s {\n%s%s\n})", name, strings.Join(in, ", "), out, prepare, call), nil
}
