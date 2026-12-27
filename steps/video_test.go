package steps

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

const oneStep = "\nsteps:\n  - screenshot: a\n"

func TestVideoSetting(t *testing.T) {
	for source, want := range map[string]*Video{
		"name: a":      nil,
		"video: false": nil,
		"video: true":  {},
		"video: {format: gif, size: 960x540, quality: low, fps: 5, show_actions: true, with_secrets: true}": {
			Format: "gif", Size: &Viewport{960, 540}, Quality: "low", FPS: 5, ShowActions: true, WithSecrets: true,
		},
		"video:\n  quality: medium\n  show_actions: false": {Quality: "medium"},
		`video: {"format": "mp4"}`:                         {Format: "mp4"},
	} {
		script, err := Parse([]byte(source + oneStep))
		if err != nil {
			t.Errorf("%s: %v", source, err)
			continue
		}
		if !reflect.DeepEqual(script.Video, want) {
			t.Errorf("%s: %+v, want %+v", source, script.Video, want)
		}
		checkRoundTrip(t, script)
		if err := newSchemaCheck(t).document(t, source+oneStep); err != nil {
			t.Errorf("the schema refuses %s: %v", source, err)
		}
	}
	out, err := Marshal(mustParse(t, "video: {}"+oneStep))
	if err != nil || !strings.HasPrefix(string(out), "video: true\n") {
		t.Errorf("%v\n%s", err, out)
	}
}

func TestMistakesInVideo(t *testing.T) {
	// The schema cannot say what is wrong with a size or with a gif that is too fast.
	for source, want := range map[string]string{
		"video: yes":                      `1:8: write true, or the settings, such as {format: mp4, quality: high}, not "yes"`,
		"video: gif":                      `1:8: write true, or the settings, such as {format: mp4, quality: high}, not "gif"`,
		"video: [gif]":                    `1:8: write true, or the settings, such as {format: mp4, quality: high}, not a list`,
		"video:":                          `1:7: write true, or the settings, such as {format: mp4, quality: high}, not an empty value`,
		"video: {type: gif}":              `1:9: unknown key "type", did you mean format?`,
		"video: {resolution: 640x360}":    `1:9: unknown key "resolution", did you mean size?`,
		"video: {framerate: 5}":           `1:9: unknown key "framerate", did you mean fps?`,
		"video: {pointer: true}":          `1:9: unknown key "pointer", did you mean show_actions?`,
		"video: {bitrate: 5}":             `1:9: unknown key "bitrate", did you mean quality?`,
		"video: {codec: h264}":            `1:9: unknown key "codec", did you mean format?`,
		"video: {sound: true}":            `1:9: unknown key "sound", use one of format, size, quality, fps, show_actions, with_secrets`,
		"video: {format: webm}":           `1:17: unknown format "webm", use one of mp4, gif`,
		"video: {format: '{{format}}'}":   `1:17: unknown format "{{format}}", use one of mp4, gif`,
		"video: {quality: best}":          `1:18: unknown quality "best", did you mean high?`,
		"video: {quality: 80}":            `1:18: unknown quality "80", use one of low, medium, high`,
		"video: {size: big}":              `1:15: write width x height, such as 1280x720`,
		"video: {size: 1x5}":              `1:15: width and height go from 2 to 4096`,
		"video: {size: 5000x500}":         `1:15: width and height go from 2 to 4096`,
		"video: {fps: 0}":                 `1:14: fps goes from 1 to 60, not 0`,
		"video: {fps: 61}":                `1:14: fps goes from 1 to 60, not 61`,
		"video: {fps: fast}":              `1:14: "fast" is not a whole number`,
		"video: {format: gif, fps: 60}":   `1:27: a gif has at most 50 pictures a second, not 60`,
		"video: {show_actions: 1}":        `1:23: write true or false, not "1"`,
		"video: true\nvideo: true":        `2:1: "video" is written twice, first on line 1`,
		"record_video: true":              `1:1: unknown key "record_video", did you mean video?`,
		"video: {fps: 5, fps: 5}":         `1:17: "fps" is written twice, first on line 1`,
		"video: {quality: low, nope: ''}": `1:23: unknown key "nope", use one of format, size, quality, fps, show_actions, with_secrets`,
	} {
		if _, err := Parse([]byte(source + oneStep)); err == nil || err.Error() != want {
			t.Errorf("%s\n got %v\nwant %s", source, err, want)
		}
		if strings.Contains(source, "size:") || strings.Contains(source, "gif, fps") || strings.Contains(source, "twice") || strings.Count(source, "video") > 1 || strings.Count(source, "fps") > 1 {
			continue
		}
		if newSchemaCheck(t).document(t, source+oneStep) == nil {
			t.Errorf("the schema accepts %s", source)
		}
	}
	for name, v := range map[string]Video{
		"format":  {Format: "avi"},
		"quality": {Quality: "none"},
		"fps":     {FPS: -1},
		"size":    {Size: &Viewport{}},
	} {
		s := &Script{Video: &v, Steps: []Step{{Screenshot: "a"}}}
		if err := s.Validate(); err == nil || !strings.HasPrefix(err.Error(), "video."+name+": ") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A program that keeps the setting in a form of its own reads the same JSON.
func TestVideoInJSON(t *testing.T) {
	var node struct {
		Video *Video `json:"video,omitempty"`
	}
	for source, want := range map[string]string{
		`{}`:              `{}`,
		`{"video": null}`: `{}`,
		`{"video": true}`: `{"video":{}}`,
		`{"video": {}}`:   `{"video":{}}`,
		`{"video": {"size": "960x540", "fps": 5, "with_secrets": true}}`: `{"video":{"size":"960x540","fps":5,"with_secrets":true}}`,
	} {
		node.Video = nil
		if err := json.Unmarshal([]byte(source), &node); err != nil {
			t.Errorf("%s: %v", source, err)
		}
		if out, err := json.Marshal(node); err != nil || string(out) != want {
			t.Errorf("%s: %s, %v", source, out, err)
		}
	}
	for source, want := range map[string]string{
		`{"video": false}`:        "without a video, leave the key out",
		`{"video": {"fp": 5}}`:    "unknown key",
		`{"video": {"fps": "x"}}`: "not a whole number",
	} {
		if err := json.Unmarshal([]byte(source), &node); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", source, err)
		}
	}
}
