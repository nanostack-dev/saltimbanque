package main

import (
	"go/ast"
	"regexp"
	"strings"
)

// A comment comes with its example, which is for package saltimbanque. These rules turn it into
// one for a test, in this order. TestExamplesCompile compiles the result.
var exampleRules = []struct{ from, to string }{
	{`\n\t*if err != nil \{\n\t*return (nil, )?err\n\t*\}`, ""},
	{`(?m)^(\t*)if (?:_, )?err := (.*); err != nil \{\n\t*return (?:nil, )?err\n\t*\}`, "$1$2"},
	{`errors\.Join\(err, (.*)\)`, "$1"},

	{`func\(ctx context\.Context\) error`, "func()"},
	{`func\(ctx context\.Context, `, "func("},
	{`(?m)\) error \{$`, ") {"},
	{`(?m)\) \(any, error\) \{$`, ") any {"},
	{`(?m)^(\t*return .*), nil$`, "$1"},

	{`\(ctx(, |\))`, "($1"},
	{`\(, `, "("},
	{`(?m)^(\t*)(?:_, )?err :?= `, "$1"},
	{`, err := `, " := "},

	{`saltimbanque\.Expect\((.*?\)?)\)\.To`, "p.Expect($1).To"},
	{`saltimbanque\.ExpectPage\(page\)`, "p.ExpectPage()"},
	{`saltimbanque\.ExpectResponse\(`, "p.ExpectResponse("},
	{`saltimbanque\.Next\(`, "saltimbanquetest.Next(p, "},
	{`\bpage\b`, "p"},
	{`From: answer\b`, "From: answer.Unwrap()"},
	{`browser := .*\n// \.\.\.\n`, ""}, // Main starts it
}

var compiledRules = func() (all []*regexp.Regexp) {
	for _, r := range exampleRules {
		all = append(all, regexp.MustCompile(r.from))
	}
	return all
}()

var (
	wrappedType = regexp.MustCompile(`\*saltimbanque\.(\w+)`)
	lastReturn  = regexp.MustCompile(`(?m)^(\t*)return (.*)$`)
)

// lines returns the comment of a wrapper.
func (g *generator) lines(group *ast.CommentGroup) []string {
	const inside = "//\t"
	var out, code []string
	flush := func() {
		if len(code) == 0 {
			return
		}
		for line := range strings.SplitSeq(g.example(strings.Join(code, "\n")), "\n") {
			out = append(out, strings.TrimRight(inside+line, "\t"))
		}
		code = nil
	}
	for i, line := range group.List {
		text, isCode := strings.CutPrefix(line.Text, inside)
		// An empty line can be in the middle of an example.
		isCode = isCode || line.Text == "//" && len(code) > 0 && i+1 < len(group.List) && strings.HasPrefix(group.List[i+1].Text, inside)
		if isCode {
			if line.Text == "//" {
				text = ""
			}
			code = append(code, text)
			continue
		}
		flush()
		out = append(out, line.Text)
	}
	flush()
	return out
}

func (g *generator) example(code string) string {
	for i, r := range compiledRules {
		code = r.ReplaceAllString(code, exampleRules[i].to)
	}
	code = wrappedType.ReplaceAllStringFunc(code, func(name string) string {
		if _, ok := g.receivers[strings.TrimPrefix(name, "*saltimbanque.")]; ok {
			return strings.Replace(name, "saltimbanque", "saltimbanquetest", 1)
		}
		return name
	})
	if strings.Contains(code, " any {") {
		return code // its function returns something
	}
	return lastReturn.ReplaceAllString(code, "$1$2")
}
