package conformance

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/nanostack-dev/saltimbanque"
)

func init() {
	register(area{commands: map[string]func(*runner, *args){
		// match-aria LOCATOR|page [not] [timeout=] <<
		"match-aria": func(r *runner, a *args) {
			target, o := a.next(), a.options().only("not", "timeout")
			template := takeBlock(a)
			ctx, cancel := r.limited(o)
			defer cancel()
			if target == "page" {
				e := saltimbanque.ExpectPage(r.page)
				if o.has("not") {
					e = e.Not()
				}
				check(e.ToMatchAriaSnapshot(ctx, template))
				return
			}
			e := saltimbanque.Expect(locate(r.at(), target))
			if o.has("not") {
				e = e.Not()
			}
			check(e.ToMatchAriaSnapshot(ctx, template))
		},
		// aria LOCATOR|page [ai] [boxes] [depth=] [match] <<
		//
		// match also compares the block with match-aria.
		"aria": func(r *runner, a *args) {
			target, o := a.next(), a.options().only("ai", "boxes", "depth", "match")
			var opts []saltimbanque.AriaOption
			if o.has("ai") {
				opts = append(opts, saltimbanque.AriaForAI())
			}
			if o.has("boxes") {
				opts = append(opts, saltimbanque.AriaBoxes())
			}
			if o.has("depth") {
				n, err := strconv.Atoi(o.get("depth"))
				check(err)
				opts = append(opts, saltimbanque.AriaDepth(n))
			}
			want := outdent(takeBlock(a))
			var got string
			var err error
			var tree json.RawMessage
			if target == "page" {
				got, err = r.page.AriaSnapshot(r.ctx, opts...)
			} else {
				got, err = locate(r.at(), target).AriaSnapshot(r.ctx, opts...)
			}
			check(err)
			if !strings.HasPrefix(want, "[") {
				equal(got, want)
				if o.has("match") {
					check(saltimbanque.Expect(locate(r.at(), target)).ToMatchAriaSnapshot(r.ctx, want))
				}
				return
			}
			if target == "page" {
				tree, err = r.page.AriaTree(r.ctx, opts...)
			} else {
				tree, err = locate(r.at(), target).AriaTree(r.ctx, opts...)
			}
			check(err)
			equal(parseJSON(string(tree)), parseJSON(want))
		},
	}})
}

// takeBlock returns the block with the space in front of its first line.
func takeBlock(a *args) string {
	if !a.hasBlock {
		failf("a block is missing")
	}
	a.hasBlock = false
	return a.block
}

// outdent removes the space that all lines of a block have.
func outdent(block string) string {
	lines := strings.Split(strings.TrimRight(block, "\n "), "\n")
	indent := len(lines[0]) - len(strings.TrimLeft(lines[0], " "))
	for i, line := range lines {
		lines[i] = strings.TrimPrefix(line, strings.Repeat(" ", indent))
	}
	return strings.Join(lines, "\n")
}
