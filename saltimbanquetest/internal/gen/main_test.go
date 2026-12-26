package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWrappersAreCurrent(t *testing.T) {
	code, test, err := generate("../../..")
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string][]byte{"wrappers.go": code, "wrapped_test.go": test} {
		got, err := os.ReadFile("../../" + name)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s is out of date: run go generate ./saltimbanquetest", name)
		}
	}
}

// scope is what the wrappers use of package saltimbanquetest.
const scope = `package saltimbanquetest

import (
	"context"

	"github.com/nanostack-dev/saltimbanque"
)

type scope struct{}

func (s *scope) Helper()                                      {}
func (s *scope) call() (context.Context, context.CancelFunc)  { return nil, nil }
func (s *scope) check(error)                                  {}
func (s *scope) within(context.Context) *scope                { return s }
func (s *scope) elsewhere(func()) error                       { return nil }
func (s *scope) wrapPage(*saltimbanque.Page) *Page            { return nil }
func orNil[F any](bool, F) (none F)                           { return none }
func unwrapAll([]*Locator) []*saltimbanque.Locator            { return nil }
func wrapAll[A, B any]([]A, func(A) B) []B                    { return nil }
func wrapMap[A, B any](map[string]A, func(A) B) map[string]B  { return nil }
`

// packages are those that TestRules has compiled.
type packages map[string]*types.Package

func (p packages) Import(path string) (*types.Package, error) {
	if p[path] == nil {
		return nil, fmt.Errorf("no package %s", path)
	}
	return p[path], nil
}

// TestRules applies the rules to a library that has every kind of signature.
func TestRules(t *testing.T) {
	code, _, err := generate("testdata")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"func Has(l *Locator) saltimbanque.HandlerOption {",
		"func Mask(l ...*Locator) saltimbanque.HandlerOption {",
		"func (p *Page) URL() string {",
		"func (p *Page) Close() {",
		"func (p *Page) All() []*Locator {",
		"func (p *Page) ByName() map[string]*Locator {",
		"func (p *Page) Within(f saltimbanque.Finder) *Locator {",
		"func (p *Page) Popup(action func()) *Page {",
		"func (p *Page) Dialog(action func(), answer func(*Dialog)) *Dialog {",
		"func (p *Page) OnDialog(fn func(*Dialog)) *saltimbanque.Listener {",
		"func (p *Page) OnPopup(fn func(*Page)) *saltimbanque.Listener {",
		"func (p *Page) OnError(fn func(name string, url string)) *saltimbanque.Listener {",
		"func (p *Page) WaitForURL(m saltimbanque.Match) {",
		"func (p *Page) Filter(keep func(l *Locator, i int) bool) []*Locator {",
		"func (p *Page) Route(pattern any, handler func(r *Route), opts ...saltimbanque.HandlerOption) *saltimbanque.Listener {",
		"func (p *Page) Expose(name string, fn func(call *Call) any) *saltimbanque.Listener {",
		"func (p *Page) AddLocatorHandler(l *Locator, handler func(l *Locator), opts ...saltimbanque.HandlerOption) *saltimbanque.Listener {",
		"func (l *Locator) Texts() []string {",
		"func (r *Route) Fulfill(reply saltimbanque.Reply) {",
		"func (c *Call) Page() *Page {",
		"func (d *Dialog) Accept(text ...string) {",
		"func (p *Page) Opener() *Dialog {",
		"return p.s.wrapDialog(v0)",
		// The page hears of a failure, and what the function gets uses its context.
		`fn == nil, func(ctx context.Context, v0 *saltimbanque.Call) (r0 any, err error) {
		s := p.s.within(ctx)
		err = s.elsewhere(func() { r0 = fn(&Call{s, v0}) })
		return r0, err
	}`,
	} {
		if !strings.Contains(string(code), want) {
			t.Errorf("no %s", want)
		}
	}
	for _, not := range []string{"func Times(", ") Stop(", ") Save(", "Load("} {
		if strings.Contains(string(code), not) {
			t.Errorf("%s needs no wrapper", not)
		}
	}

	fset, compiled := token.NewFileSet(), packages{}
	compile := func(path string, sources ...any) {
		var files []*ast.File
		for _, source := range sources {
			f, err := parser.ParseFile(fset, path, source, 0)
			if err != nil {
				t.Fatal(err)
			}
			files = append(files, f)
		}
		pkg, err := (&types.Config{Importer: compiled}).Check(path, fset, files, nil)
		if err != nil {
			t.Fatalf("%v\n%s", err, code)
		}
		compiled[path] = pkg
	}
	source, err := os.ReadFile("testdata/library.go")
	if err != nil {
		t.Fatal(err)
	}
	compile("context", "package context; type Context interface{ Err() error }; type CancelFunc func()")
	compile("io", "package io; type Reader interface{ Read([]byte) (int, error) }")
	compile("github.com/nanostack-dev/saltimbanque", source)
	compile("saltimbanquetest", code, scope)

	unmarked := filepath.Join(t.TempDir(), "library.go")
	if err := os.WriteFile(unmarked, bytes.Replace(source, []byte("//saltimbanquetest:plain"), nil, 1), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := generate(filepath.Dir(unmarked)); err == nil || !strings.Contains(err.Error(), "State.Save: takes a context or can fail") {
		t.Errorf("a type that can fail has no wrapper, and nobody says so: %v", err)
	}
}
