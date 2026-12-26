package conformance

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nanostack-dev/saltimbanque"
	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

func init() {
	register(area{commands: map[string]func(*runner, *args){
		// persistent PROFILE [arg=SWITCH] [extension=NAME] [OPTIONS] starts a browser that keeps
		// the profile, in place of the context of the case. "temporary" is no profile.
		"persistent": func(r *runner, a *args) {
			dir := a.next()
			o := a.options()
			o.only(slices.AppendSeq([]string{"arg", "extension"}, maps.Keys(contextOptions))...)
			if dir == "temporary" {
				dir = ""
			} else {
				if r.profiles == "" {
					r.profiles = r.t.TempDir()
				}
				dir = filepath.Join(r.profiles, dir)
			}
			opts := []saltimbanque.PersistentOption{saltimbanque.Use(saltimbanque.BrowserName(*browserName))}
			for _, s := range o.settings() {
				opts = append(opts, s)
			}
			var special saltimbanque.ChromiumOptions
			if o.has("arg") {
				special.Args = []string{o.get("arg")}
			}
			if o.has("extension") {
				path := testserver.AssetDir(r.t, "extension-mv3-"+o.get("extension"))
				special.Channel = "chromium"
				special.DropArgs = []string{"--disable-extensions"}
				special.Args = append(special.Args, "--disable-extensions-except="+path, "--load-extension="+path)
			}
			c, err := saltimbanque.LaunchPersistent(r.ctx, dir, append(opts, saltimbanque.WithChromium(special))...)
			check(err)
			r.t.Cleanup(func() { _ = c.Close() })
			r.browser = c.Browser()
			r.use(c, c.Pages()[0])
		},
		// other-context [OPTIONS]: a page of a new context in the same browser
		"other-context": func(r *runner, a *args) { r.openContext(a.options()) },
	}, native: map[string]func(*testing.T){}})
}

func needsFFmpeg(s script) bool {
	return slices.ContainsFunc(s.lines, func(l statement) bool { return strings.HasSuffix(l.text, " webm") })
}

func hasExtension(s script) bool {
	return slices.ContainsFunc(s.lines, func(l statement) bool { return strings.Contains(l.text, " extension=") })
}
