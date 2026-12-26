package conformance

import (
	"os"
	"strconv"
	"strings"

	"github.com/nanostack-dev/saltimbanque"
	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

func init() {
	register(area{options: map[string]func(string) saltimbanque.ContextOption{
		// video=page or video=WIDTHxHEIGHT, and video=...@N for the most pictures in one second
		"video": func(v string) saltimbanque.ContextOption {
			size, rate, timed := strings.Cut(v, "@")
			var opts []saltimbanque.VideoOption
			if size != "page" {
				opts = append(opts, saltimbanque.VideoSize(parseSize(size)))
			}
			if timed {
				n, err := strconv.Atoi(rate)
				check(err)
				opts = append(opts, saltimbanque.FPS(n))
			}
			return saltimbanque.RecordVideo(opts...)
		},
	}, commands: map[string]func(*runner, *args){
		// paint COLOR... gives the page these colors, each for a moment.
		"paint": func(r *runner, a *args) {
			for !a.empty() {
				check(r.page.Evaluate(r.ctx, `color => new Promise(ok => {
					document.body.style.background = color;
					requestAnimationFrame(() => setTimeout(ok, 500));
				})`, nil, a.next()))
			}
		},
		// video none | save FILE | delete: the video of the page
		"video": func(r *runner, a *args) {
			video := r.page.Video()
			switch what := a.next(); what {
			case "none":
				equal(video == nil, true)
			case "save":
				check(video.SaveAs(r.ctx, r.harFile(a.next()+video.Ext())))
			case "delete":
				check(video.Delete(r.ctx))
			default:
				failf("video has no %q", what)
			}
		},
		// played FILE JSON plays it and compares what play.js of the test server says, see fits
		"played": func(r *runner, a *args) {
			path, want := r.harFile(a.next()), parseJSON(a.rest())
			if _, err := os.Stat(path + ".webm"); err == nil {
				path += ".webm"
			} else {
				path += ".mp4"
			}
			script, err := testserver.Asset("play.js")
			check(err)
			player, err := r.browser.NewPage(r.ctx)
			check(err)
			defer func() { check(player.Close()) }()
			check(player.SetContent(r.ctx, `<input type=file>`))
			input := player.Locator("input")
			check(input.SetInputFiles(r.ctx, saltimbanque.File{Path: path}))
			var got any
			check(input.Evaluate(r.ctx, string(script), &got))
			check(fits(got, want, "the video"))
		},
	}})
}
