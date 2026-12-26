package conformance

import (
	"bytes"
	"encoding/json"
	"image/color"
	"image/jpeg"
	"slices"
	"sync"
	"time"

	"github.com/nanostack-dev/saltimbanque"
)

// pictured is what the function of one screencast has got. Each has its own: a picture of the one
// before can still be on its way when the next one starts.
type pictured struct {
	free chan struct{} // the function waits until it is closed

	mu     sync.Mutex
	frames []saltimbanque.ScreencastFrame
}

func (p *pictured) add(f saltimbanque.ScreencastFrame) {
	p.mu.Lock()
	p.frames = append(p.frames, f)
	p.mu.Unlock()
	<-p.free
}

func (p *pictured) all() []saltimbanque.ScreencastFrame {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.frames)
}

func init() {
	register(area{commands: map[string]func(*runner, *args){
		// cast start [file=NAME] [mp4] [pictures] [held] [size=WxH] [fps=N]
		//	mp4 is what Playwright makes only when the name asks for it.
		// cast stop
		// cast seen JSON      compares the pictures: {count, width, height, page: [W, H], color}, see fits
		// cast quiet          waits until none has come for a second
		// cast release        ends held
		// cast more           waits for one more
		// cast actions JSON   {duration, position, noCursor, title, highlight, point}
		// cast overlay NAME MS HTML
		// cast remove NAME    ends an overlay, or the actions with the name actions
		// cast hide | cast show
		// cast chapter MS TITLE DESCRIPTION
		"cast": func(r *runner, a *args) {
			cast := r.page.Screencast()
			if r.overlays == nil {
				r.overlays = map[string]*saltimbanque.Listener{}
			}
			switch what := a.next(); what {
			case "start":
				r.startCast(a.options().only("file", "mp4", "webm", "pictures", "held", "size", "fps"))
			case "stop":
				check(cast.Stop(r.ctx))
			case "seen":
				check(fits(r.castSeen(), parseJSON(a.rest()), "the pictures"))
			case "quiet":
				for last := -1; last != r.castCount(); {
					last = r.castCount()
					time.Sleep(time.Second)
				}
			case "release":
				close(r.pictured.free)
			case "more":
				before := r.castCount()
				r.soon(func() error { return fits(r.castCount() > before, true, "there is one more") })
			case "actions":
				var style struct {
					Duration                          int
					NoCursor                          bool
					Position, Title, Highlight, Point string
				}
				check(json.Unmarshal([]byte(a.rest()), &style))
				marks, err := cast.ShowActions(r.ctx, saltimbanque.ActionStyle{
					Duration: time.Duration(style.Duration) * time.Millisecond, NoCursor: style.NoCursor,
					Position: style.Position, Title: style.Title, Highlight: style.Highlight, Point: style.Point,
				})
				check(err)
				r.overlays["actions"] = marks
			case "overlay":
				name, ms := a.next(), atoi(a.next())
				shown, err := cast.ShowOverlay(r.ctx, a.rest(), time.Duration(ms)*time.Millisecond)
				check(err)
				r.overlays[name] = shown
			case "remove":
				r.overlays[a.next()].Stop()
			case "hide":
				check(cast.HideOverlays(r.ctx))
			case "show":
				check(cast.ShowOverlays(r.ctx))
			case "chapter":
				ms, title := atoi(a.next()), a.next()
				check(cast.ShowChapter(r.ctx, title, a.next(), time.Duration(ms)*time.Millisecond))
			default:
				failf("cast has no %q", what)
			}
		},
	}})
}

func (r *runner) startCast(o options) {
	var opts []saltimbanque.ScreencastOption
	if o.has("file") {
		kind := ".mp4"
		if o.has("webm") {
			kind = ".webm" // as Playwright always does
		}
		opts = append(opts, saltimbanque.VideoFile(r.harFile(o.get("file")+kind)))
	}
	if o.has("size") {
		opts = append(opts, saltimbanque.VideoSize(parseSize(o.get("size"))))
	}
	if o.has("fps") {
		opts = append(opts, saltimbanque.FPS(atoi(o.get("fps"))))
	}
	var got *pictured
	if o.has("pictures") {
		got = &pictured{free: make(chan struct{})}
		if !o.has("held") {
			close(got.free)
		}
		opts = append(opts, saltimbanque.OnFrame(got.add))
	}
	check(r.page.Screencast().Start(r.ctx, opts...))
	if got != nil {
		r.pictured = got
	}
}

func (r *runner) castCount() int { return len(r.pictured.all()) }

// castSeen tells of the last picture and how many there are.
func (r *runner) castSeen() any {
	frames := r.pictured.all()
	n := len(frames)
	if n == 0 {
		return map[string]any{"count": 0.0}
	}
	last := frames[n-1]
	image, err := jpeg.Decode(bytes.NewReader(last.JPEG))
	check(err)
	size := image.Bounds()
	c := color.RGBAModel.Convert(image.At(size.Dx()/2, size.Dy()/2)).(color.RGBA)
	name := "other"
	for known, is := range map[string]bool{"red": c.R > 185 && c.G < 70 && c.B < 70, "blue": c.B > 185 && c.G < 70 && c.R < 70, "white": c.R > 185 && c.G > 185 && c.B > 185} {
		if is {
			name = known
		}
	}
	return asJSON(map[string]any{
		"count": n, "width": size.Dx(), "height": size.Dy(), "page": []int{last.Width, last.Height}, "color": name,
	})
}
