package steps

import (
	"gopkg.in/yaml.v3"
)

// The recording of a run.

// Video asks for a video of the run. The zero value has all defaults. Run records only when the
// program gives it a place for the file, see Options.Video.
type Video struct {
	Format string `json:"format,omitempty"` // mp4 or gif; mp4 when empty
	// Size is that of the picture, which keeps the shape of the page inside it. The default is the
	// size of the page.
	Size    *Viewport `json:"size,omitempty"`
	Quality string    `json:"quality,omitempty"` // low, medium or high; high when empty
	FPS     int       `json:"fps,omitempty"`     // pictures a second at most; 25 when 0, for a gif 10
	// ShowActions shows the pointer, an outline and a label before each action.
	ShowActions bool `json:"show_actions,omitempty"`
	// WithSecrets allows the video of a run with secrets, see Options.VideoWithSecrets.
	WithSecrets bool `json:"with_secrets,omitempty"`
}

// UnmarshalJSON reads an object with the keys of video, or true for all defaults.
func (v *Video) UnmarshalJSON(data []byte) error {
	return readJSON(data, func(d *decoder, n *yaml.Node) {
		read := d.video(n, "")
		if read == nil {
			d.fail(n, "", "without a video, leave the key out")
			return
		}
		*v = *read
	})
}

const (
	maxVideoSide = 4096
	maxFPS       = 60
	maxGIFRate   = 50 // players show a shorter picture for 100 ms
)

const videoUsage = "write true, or the settings, such as {format: mp4, quality: high}, not %s"

var videoKeys = []field[Video]{
	str("format", "Kind of the file. The default is mp4.", func(v *Video) *string { return &v.Format }).withEnum("mp4", "gif"),
	{
		name: "size", doc: "Size of the picture, such as 960x540. It keeps the shape of the page. The default is the size of the page.",
		schema: object{"type": "string", "pattern": "^[1-9][0-9]*x[1-9][0-9]*$"},
		set:    func(d *decoder, n *yaml.Node, path string, v *Video) { v.Size = d.viewport(n, path) },
		get:    func(v *Video) any { return deref(v.Size) },
		check: func(c *validator, path string, v *Video) {
			if !within(v.Size.Width, 2, maxVideoSide) || !within(v.Size.Height, 2, maxVideoSide) {
				c.report(path, "width and height go from 2 to %d", maxVideoSide)
			}
		},
	},
	str("quality", "How good the picture is, for a file of less bytes. The default is high.", func(v *Video) *string { return &v.Quality }).withEnum("low", "medium", "high"),
	videoRate(number("fps", "Pictures a second at most. The default is 25, for a gif 10.", func(v *Video) *int { return &v.FPS }).withRange(1, maxFPS)),
	flag("show_actions", "Show the pointer, an outline and a label before each action. The run takes longer.", func(v *Video) *bool { return &v.ShowActions }),
	flag("with_secrets", "Record a run with secrets too: everybody who gets the video sees what the page shows of them.", func(v *Video) *bool { return &v.WithSecrets }),
}

func videoRate(f field[Video]) field[Video] {
	set := f.set
	f.set = func(d *decoder, n *yaml.Node, path string, v *Video) {
		if set(d, n, path, v); v.FPS == 0 {
			d.fail(n, path, "fps goes from 1 to %d, not 0", maxFPS)
		}
	}
	return f.withCheck(func(c *validator, path string, v *Video) {
		if v.Format == "gif" && v.FPS > maxGIFRate && v.FPS <= maxFPS {
			c.report(path, "a gif has at most %d pictures a second, not %d", maxGIFRate, v.FPS)
		}
	})
}

var videoKeyByName = index(videoKeys)

var videoWords = map[string]string{
	"type": "format", "kind": "format", "codec": "format", "extension": "format",
	"width": "size", "height": "size", "resolution": "size", "dimensions": "size", "viewport": "size", "scale": "size",
	"bitrate": "quality", "crf": "quality", "compression": "quality", "colors": "quality",
	"framerate": "fps", "rate": "fps", "frames": "fps",
	"pointer": "show_actions", "cursor": "show_actions", "actions": "show_actions", "highlight": "show_actions", "labels": "show_actions",
	"secrets": "with_secrets", "allowsecrets": "with_secrets",
}

// video reads true, false or the settings. It returns nil without a video.
func (d *decoder) video(n *yaml.Node, path string) *Video {
	v := &Video{}
	if n.Kind == yaml.MappingNode {
		d.mapping(n, path, vocabulary{what: "key", known: names(videoKeys), words: videoWords}, func(key string, value *yaml.Node, path string) {
			videoKeyByName[key].set(d, value, path, v)
		})
		return v
	}
	switch {
	case n.Kind != yaml.ScalarNode || isEmpty(n):
		d.fail(n, path, videoUsage, describe(n))
	case n.Value == "false":
		return nil
	case n.Value != "true":
		d.fail(n, path, videoUsage, quote(n.Value))
	}
	return v
}

var videoFields = []field[Script]{{
	name: "video", doc: "Record a video of the run: true, or its settings.",
	schema: object{"oneOf": []object{{"type": "boolean"}, ref("video")}},
	set:    func(d *decoder, n *yaml.Node, path string, s *Script) { s.Video = d.video(n, path) },
	get:    func(s *Script) any { return unlessNil(s.Video) },
	check:  func(v *validator, path string, s *Script) { v.fields(setFields(videoKeys, s.Video), path) },
}}

func (v *Video) flow() string {
	if *v == (Video{}) {
		return "true"
	}
	return flowFields(videoKeys, v)
}
