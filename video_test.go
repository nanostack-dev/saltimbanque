package saltimbanque

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

// clip is what a player says of a video.
type clip struct {
	Width, Height int
	Seconds       float64
	Colors        []string // in the middle of the picture, without repeats
}

// play plays a video in a browser and says what it saw.
func play(t *testing.T, b *Browser, path string) (c clip) {
	t.Helper()
	player := pageOf(t, b)
	content(t, player, `<input type=file>`)
	js, err := testserver.Asset("play.js")
	do(t, err)
	input := player.Locator("input")
	do(t, input.SetInputFiles(testContext(t), File{Path: path}))
	do(t, input.Evaluate(testContext(t), string(js), &c))
	do(t, player.Close())
	return c
}

// paint gives the whole page a color, and returns when the page has shown it for a while.
func paint(t *testing.T, p *Page, colors ...string) {
	t.Helper()
	for _, color := range colors {
		script[any](t, p, `color => new Promise(ok => {
			document.body.style.background = color;
			requestAnimationFrame(() => setTimeout(ok, 400));
		})`, color)
	}
}

func saved(t *testing.T, v *Video) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "videos", "one"+v.Ext())
	do(t, v.SaveAs(testContext(t), path))
	return path
}

func sees(t *testing.T, got clip, size driver.Size, colors ...string) {
	t.Helper()
	if got.Width != size.Width || got.Height != size.Height {
		t.Errorf("the video has %d by %d, want %d by %d", got.Width, got.Height, size.Width, size.Height)
	}
	missing := slices.Clone(colors)
	for _, c := range got.Colors {
		if len(missing) > 0 && missing[0] == c {
			missing = missing[1:]
		}
	}
	if len(missing) > 0 {
		t.Errorf("the video shows %v, want %v", got.Colors, colors)
	}
}

func TestVideo(t *testing.T) {
	b, s := launchBrowser(t), startServer(t)
	s.Handle("/one", testserver.Route{Body: `<body style="background:red">`})
	s.Handle("/two", testserver.Route{Body: `<body style="background:blue">`})
	for name, c := range map[string]struct {
		opts []ContextOption
		size driver.Size
	}{
		"as the page":   {nil, driver.Size{Width: 1280, Height: 720}},
		"smaller":       {[]ContextOption{RecordVideo(VideoSize(400, 400), FPS(10))}, driver.Size{Width: 400, Height: 224}},
		"a phone":       {[]ContextOption{Device("iPhone 13")}, driver.Size{Width: 390, Height: 664}},
		"a large page":  {[]ContextOption{Viewport(2400, 1200)}, driver.Size{Width: 1920, Height: 960}},
		"no viewport":   {[]ContextOption{NoViewport()}, driver.Size{}},
		"a sharp phone": {[]ContextOption{Viewport(301, 501), DeviceScaleFactor(3)}, driver.Size{Width: 300, Height: 500}},
	} {
		t.Run(name, func(t *testing.T) {
			p := pageOf(t, b, append([]ContextOption{RecordVideo()}, c.opts...)...)
			openAt(t, p, s.Prefix+"/one")
			paint(t, p, "red", "red")
			openAt(t, p, s.Cross+"/two") // in another process
			paint(t, p, "blue", "lime")
			if name == "no viewport" {
				c.size = script[driver.Size](t, p, `() => ({ Width: innerWidth & ~1, Height: innerHeight & ~1 })`)
			}
			do(t, p.Close())
			got := play(t, p.browser, saved(t, p.Video()))
			sees(t, got, c.size, "red", "blue", "green")
			if got.Seconds < 1.2 || got.Seconds > 60 {
				t.Errorf("it takes %v seconds", got.Seconds)
			}
		})
	}
}

// The first color of a popup is there: it is filmed before it runs a script. So is what a page
// shows right before it closes.
func TestVideoOfAPopup(t *testing.T) {
	s := startServer(t)
	s.Handle("/popup", testserver.Route{Body: `<body style="background:red">`})
	p := openPage(t, RecordVideo())
	openAt(t, p, s.Prefix+"/empty.html")
	popup, err := p.Popup(testContext(t), func(context.Context) error {
		script[any](t, p, `() => { window.open('/popup', '', 'width=300,height=200') }`)
		return nil
	})
	do(t, err)
	paint(t, popup, "red", "red", "blue")
	do(t, p.Context().Close())
	sees(t, play(t, p.browser, saved(t, popup.Video())), driver.Size{Width: 300, Height: 200}, "red", "blue")
	if p.Video() == popup.Video() {
		t.Error("both pages have the same video")
	}
}

// A page that rests sends no pictures, and its video is as long as it was open all the same.
func TestVideoOfAStillPage(t *testing.T) {
	t.Parallel()
	p := openPage(t, RecordVideo())
	content(t, p, `<body style="background:red">`)
	begin := time.Now()
	eventually(t, "some seconds are over", func() bool { return time.Since(begin) > 3*time.Second })
	do(t, p.Close())
	path := saved(t, p.Video())
	if got := play(t, p.browser, path); got.Seconds < 2 {
		t.Errorf("it takes %v seconds", got.Seconds)
	}
	if info, err := os.Stat(path); err != nil || info.Size() > 20<<10 {
		t.Errorf("%v, %v", info, err)
	}
}

const moving = `<body style="margin:0"><div id=box style="position:absolute;inset:0"></div><script>
	let n = 0;
	const turn = () => { box.style.background = ['red', 'blue'][n++ >> 4 & 1]; box.style.left = n % 7 + 'px'; requestAnimationFrame(turn) };
	turn();
</script>`

// hasPart reports whether a video that is being copied has a complete part. Before that it can
// have many bytes that nobody can play.
func hasPart(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return false
	}
	name := ""
	for at := int64(0); name != "mdat"; {
		if name, _, at = boxAt(f, at, info.Size()); at == 0 {
			return false
		}
	}
	return true
}

// Whatever ends a page, its video can be played or an error says why not.
func TestVideoThatIsCutOff(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]func(*testing.T, *Page){
		"the page crashes": func(t *testing.T, p *Page) { _, _ = p.Goto(testContext(t), "chrome://crash") },
		"it closes itself": func(t *testing.T, p *Page) { script[any](t, p, `() => { setTimeout(() => window.close()) }`) },
		"the browser dies": func(t *testing.T, p *Page) { do(t, processOf(p.browser).cmd.Process.Kill()) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := launchBrowser(t)
			p := pageOf(t, b, RecordVideo())
			content(t, p, moving)
			eventually(t, "a part is there", func() bool { return hasPart(p.Video().path) })
			end(t, p)
			path := saved(t, p.Video())
			if name == "the browser dies" {
				b = launchBrowser(t)
			}
			sees(t, play(t, b, path), driver.Size{Width: 1280, Height: 720}, "red", "blue")
			do(t, p.Video().Delete(testContext(t)))
			errorHas(t, p.Video().SaveAs(testContext(t), path), "save the video", "deleted")
		})
	}
}

func TestVideoWithoutAPart(t *testing.T) {
	t.Parallel()
	b := launchBrowser(t)
	p := pageOf(t, b, RecordVideo())
	content(t, p, `<p>hi`)
	do(t, processOf(b).cmd.Process.Kill())
	errorHas(t, p.Video().SaveAs(testContext(t), filepath.Join(t.TempDir(), "a.mp4")), "before the browser had written a part", "Page.Close")
	if left, _ := filepath.Glob(filepath.Join(processOf(b).downloads, "video-*")); len(left) > 0 {
		t.Errorf("left: %v", left)
	}
	do(t, p.Video().Delete(testContext(t)))
}

func TestVideoAndSecrets(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "a.mp4")
	for name, c := range map[string]struct {
		opts  []ContextOption
		learn func(*testing.T, *Page)
		kept  bool
	}{
		"added":       {learn: func(_ *testing.T, p *Page) { p.Context().AddSecrets("hunter2") }},
		"typed":       {learn: func(t *testing.T, p *Page) { do(t, p.Locator("input").Fill(testContext(t), "hunter2", Secret())) }},
		"credentials": {opts: []ContextOption{Credentials(HTTPCredentials{Username: "ada", Password: "hunter2", Origin: "https://shop.test"})}},
		"allowed": {opts: []ContextOption{RecordVideo(VideoWithSecrets())}, kept: true,
			learn: func(_ *testing.T, p *Page) { p.Context().AddSecrets("hunter2") }},
		"none": {kept: true},
	} {
		t.Run(name, func(t *testing.T) {
			p := openPage(t, append([]ContextOption{RecordVideo()}, c.opts...)...)
			content(t, p, `<input>`)
			if c.learn != nil {
				c.learn(t, p)
			}
			if !c.kept { // at once, although the page is open
				errorHas(t, p.Video().SaveAs(testContext(t), path), "save the video", "secret", "VideoWithSecrets")
				if left, _ := filepath.Glob(filepath.Join(processOf(p.browser).downloads, "video-*")); slices.Contains(left, p.Video().path) {
					t.Error("the file is still there")
				}
				do(t, p.Locator("input").Click(testContext(t)))
				do(t, p.Close())
				return
			}
			do(t, p.Close())
			do(t, p.Video().SaveAs(testContext(t), path))
		})
	}
}

func TestVideoFiles(t *testing.T) {
	t.Parallel()
	b := launchBrowser(t)
	p := pageOf(t, b, RecordVideo())
	content(t, p, `<body style="background:red">`)
	short, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	_, err := p.Video().Open(short)
	errorHas(t, err, "open the video", "the page is still open", "close it first")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("got %v", err)
	}
	waiting := make(chan error, 1)
	path := filepath.Join(t.TempDir(), "a.mp4")
	go func() { waiting <- p.Video().SaveAs(t.Context(), path) }()
	do(t, p.Close())
	do(t, <-waiting)
	in, err := p.Video().Open(testContext(t))
	do(t, err)
	data, err := io.ReadAll(in)
	do(t, errors.Join(err, in.Close()))
	if written, err := os.ReadFile(path); err != nil || string(written) != string(data) {
		t.Errorf("%d bytes, want %d: %v", len(written), len(data), err)
	}
	failsWith(t, p.Video().SaveAs(testContext(t), "a.webm"), ErrInvalid)
	do(t, b.Close())
	err = p.Video().SaveAs(testContext(t), path)
	failsWith(t, err, ErrClosed)
	errorHas(t, err, "save them before")

	other := launchBrowser(t)
	if pageOf(t, other).Video() != nil {
		t.Error("a page without RecordVideo has a video")
	}
	for text, o := range map[string]VideoOption{"VideoSize of 1 by 100": VideoSize(1, 100), "VideoSize of 100 by 5000": VideoSize(100, 5000), "FPS of 0": FPS(0), "FPS of 61": FPS(61)} {
		_, err := other.NewContext(testContext(t), RecordVideo(o))
		failsWith(t, err, ErrInvalid)
		errorHas(t, err, text)
	}
}

// A page can close before it has drawn anything.
func TestVideoOfAnEmptyPage(t *testing.T) {
	t.Parallel()
	for range 5 {
		p := openPage(t, RecordVideo())
		do(t, p.Close())
		if err := p.Video().SaveAs(testContext(t), filepath.Join(t.TempDir(), "a.mp4")); err != nil {
			errorHas(t, err, "has shown nothing")
		}
	}
}

// The pages that StorageState opens for itself have no video, and a film strip changes nothing.
func TestVideoOfInternalPages(t *testing.T) {
	t.Parallel()
	s := startServer(t)
	p := openPage(t, RecordVideo())
	openAt(t, p, s.Cross+"/empty.html")
	script[any](t, p, `() => { localStorage.setItem('a', 'b'); document.cookie = 'a=b' }`)
	openAt(t, p, s.Prefix+"/empty.html")
	_, err := p.Context().StorageState(testContext(t))
	do(t, err)
	if all := p.Context().allVideos(); len(all) != 1 {
		t.Errorf("%d videos, want one", len(all))
	}
}

func TestFinishVideo(t *testing.T) {
	t.Parallel()
	number := func(v ...uint32) (out string) {
		for _, n := range v {
			out += string(binary.BigEndian.AppendUint32(nil, n))
		}
		return out
	}
	box := func(name, content string) string { return number(uint32(len(content)+8)) + name + content }
	part := func(times ...uint32) string {
		run := number(0x305, uint32(len(times)), 77, 88)
		for i, n := range times {
			run += number(n, uint32(i+100))
		}
		return box("moof", box("mfhd", "xxxx")+box("traf", box("tfhd", "x")+box("trun", run))) + box("mdat", strings.Repeat("x", 5000))
	}
	start, one := box("ftyp", "xx")+box("moov", strings.Repeat("x", 600)), part(40, 50)
	large := number(1) + "mdat" + number(0, 20) + "xxxx"
	for name, c := range map[string]struct {
		text, want string
		parts      int
	}{
		"empty":             {"", "", 0},
		"no part":           {start, start, 0},
		"one":               {start + one, start + one, 1},
		"half a part":       {start + one + one[:3000], start + one, 1},
		"no pictures":       {start + one + one[:len(one)-5008], start + one, 1},
		"half a header":     {start + one + one[:5], start + one, 1},
		"with an index":     {start + one + one + box("mfra", "xxx"), start + one + one + box("mfra", "xxx"), 2},
		"other bytes":       {start + one + strings.Repeat("\x00", 50), start + one, 1},
		"a large one":       {start + large, start + large, 1},
		"at the same time":  {start + part(0, 0, 40, 50, 0), start + part(1, 1, 38, 50, 1), 1},
		"with little time":  {start + part(0, 0, 0, 2, 50), start + part(1, 1, 1, 1, 48), 1},
		"a run without end": {start + box("moof", box("traf", box("trun", number(0x100, 9, 0)[:11]))) + large, start + box("moof", box("traf", box("trun", number(0x100, 9, 0)[:11]))) + large, 1},
	} {
		f, err := os.CreateTemp(t.TempDir(), "")
		do(t, err)
		_, err = f.WriteString(c.text)
		do(t, err)
		parts, err := finishVideo(f)
		do(t, errors.Join(err, f.Close()))
		got, err := os.ReadFile(f.Name())
		do(t, err)
		if string(got) != c.want || parts != c.parts {
			t.Errorf("%s: %d parts and %q, want %d and %q", name, parts, got, c.parts, c.want)
		}
	}
}

// A recording can be over before the browser has begun with it.
func TestVideoThatEndsAtOnce(t *testing.T) {
	b := launchBrowser(t)
	for range 10 {
		c, err := b.NewContext(testContext(t), RecordVideo())
		do(t, err)
		c.OnPage(func(*Page) { c.AddSecrets("correct horse") })
		p, err := c.NewPage(testContext(t))
		do(t, err)
		do(t, p.Close())
		errorHas(t, p.Video().SaveAs(testContext(t), "a.mp4"), "VideoWithSecrets")
		do(t, c.Close())
	}
}
