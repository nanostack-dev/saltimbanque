package steps

import (
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"
)

// scriptsWith puts a text and a number into every place that can hold them.
func scriptsWith(s string, x float64, n int) []*Script {
	is, contains, matches := Is(s), &Text{Contains: s}, &Text{Matches: s}
	button := &Target{Role: "button"}
	yes, no := true, false
	list := []Step{
		{Goto: s},
		{Click: &Target{Role: "button", Name: is}, Within: &Target{Label: is, HasText: is}, Frame: Frames{{Title: is}, {CSS: s}}},
		{Click: &Target{Text: is, Exact: &no, Nth: &n}, Name: s},
		{Click: &Target{Role: "link", Name: matches, HasText: matches}, Frame: Frames{{Alt: is}}},
		{Click: &Target{Placeholder: is, Exact: &yes}, Position: &Position{x, -x}, Count: &n, Modifiers: []string{"Shift"}, Button: s},
		{Click: button, Dialog: &Answer{Accept: true, Text: &s}, TimeoutMS: n},
		{Click: button, Dialog: &Answer{Accept: s == "a"}, Opens: s},
		{Click: button, Downloads: s},
		{Click: button, Optional: true, TimeoutMS: 5},
		{Fill: &Target{TestID: s}, Value: &s},
		{Press: s, On: &Target{Title: matches}},
		{Select: &Target{CSS: s}, Option: s},
		{Select: button, Index: &n},
		{Drag: button, To: &Target{Text: matches}},
		{Drag: &Target{Label: is}, By: &Position{x, -x}, Within: button},
		{Upload: button, Files: []string{s, "b"}},
		{Expect: &Subject{Page: true}, URL: is},
		{Expect: &Subject{Page: true}, URL: contains},
		{Expect: &Subject{Page: true}, Title: matches},
		{Expect: &Subject{Page: true}, Title: contains},
		{Expect: &Subject{Page: true}, Aria: "- text: " + quote("a"+s) + "\n- list:\n    - listitem"},
		{Expect: &Subject{Page: true}, Aria: "- text: a\n- list:\n    - listitem\n"},
		{Expect: &Subject{Target: button}, Text: &s},
		{Expect: &Subject{Target: button}, Contains: s},
		{Expect: &Subject{Target: button}, Matches: s},
		{Expect: &Subject{Target: button}, State: State(s)},
		{Read: button, SaveAs: s, Attribute: s, Secret: true},
		{Read: button, SaveAs: "b", Matches: s},
		{Screenshot: s},
		{Clock: &ClockChange{FastForward: s}},
		{Clock: &ClockChange{RunFor: "1h30m"}},
		{Clock: &ClockChange{PauseAt: "2026-12-24T10:00:00.5-05:00"}, TimeoutMS: n},
		{Clock: &ClockChange{Resume: true}},
		{Clock: &ClockChange{FixedTime: "2026-12-24T10:00:00Z"}},
		{Go: Direction(s)},
		{Go: Back, Dialog: &Answer{Accept: true}, TimeoutMS: n},
		{Clock: &ClockChange{SystemTime: "2026-12-24T10:00:00Z"}},
	}
	step := []Step{{Click: button}}
	out := []*Script{
		{Name: s, Steps: step},
		{BaseURL: s, Steps: step},
		{Locale: s, Steps: step},
		{Timezone: s, Steps: step},
		{Device: s, Steps: step},
		{ColorScheme: s, Steps: step},
		{Geolocation: &Geolocation{48.85, float64(n)}, Permissions: []string{s, "camera"}, Steps: step},
		{Clock: "2026-12-24T09:00:00Z", Steps: step},
		{Clock: s, Steps: step},
		{Inputs: []string{s, "b"}, Steps: step},
		{Viewport: &Viewport{n, 5}, TimeoutMS: n, Steps: step},
		{Video: &Video{Format: s, FPS: n, ShowActions: true}, Steps: step},
		{Video: &Video{Quality: s, Size: &Viewport{n, 5}}, Steps: step},
		{FailOnPageErrors: &FailOnPageErrors{}, Steps: step},
		{FailOnPageErrors: &FailOnPageErrors{Allow: []Text{*is, *contains, *matches}}, Steps: step},
		{Overlays: []Overlay{{When: &Target{Text: matches}, Click: &Target{Label: is}, Frame: Frames{{CSS: s}, *button}}, {When: button, Click: button}}, Steps: step},
	}
	for _, s := range list {
		out = append(out, &Script{BaseURL: "https://a.example", Steps: []Step{s}})
	}
	return out
}

// checkRoundTrip checks that nothing is lost in YAML and JSON.
func checkRoundTrip(t *testing.T, script *Script) (valid bool) {
	t.Helper()
	if script.Validate() != nil {
		return false
	}
	out, err := Marshal(script)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if back, err := Parse(out); err != nil || !reflect.DeepEqual(script, back) {
		t.Fatalf("YAML: %v\n%s", err, out)
	}
	data, err := json.Marshal(script)
	if err != nil {
		t.Fatal(err)
	}
	var back Script
	if err := json.Unmarshal(data, &back); err != nil || !reflect.DeepEqual(script, &back) {
		t.Fatalf("JSON: %v\n%s", err, data)
	}
	if back, err := Parse(data); err != nil || !reflect.DeepEqual(script, back) {
		t.Fatalf("Parse of JSON: %v\n%s", err, data)
	}
	return true
}

func TestMarshalKeepsEveryText(t *testing.T) {
	for _, s := range []string{
		"Forgot password?", "What needs to be done?", "Is it? Yes", "a ? b", "?", "- a", "@ada", "input[name=a]", "Order # 12",
		"a: b", "true", "null", "007", "it's", `say "hi"`, `C:\Users`, " a ", "a\nb\r\n\tc", "\u0085\u2028\ufeff", "😀", "~", "",
	} {
		valid := 0
		for _, script := range scriptsWith(s, 1e-7, 1) {
			if checkRoundTrip(t, script) {
				valid++
			}
		}
		if s != "" && valid < 5 {
			t.Errorf("%q: only %d scripts are valid", s, valid)
		}
	}
}

func FuzzMarshal(f *testing.F) {
	for _, s := range []string{"Forgot password?", "a-1", "fr-CA", "Europe/Paris", "/a?b=c d#e", `^a(\d+)$`, "{{a}} b", "Control+A", "left"} {
		f.Add(s, 1.5, 2)
	}
	f.Fuzz(func(t *testing.T, s string, x float64, n int) {
		for _, script := range scriptsWith(s, x, n) {
			checkRoundTrip(t, script)
		}
	})
}

func TestMarshalRefusesWhatParseCannotRead(t *testing.T) {
	button := &Target{Role: "button"}
	large := strings.Repeat("a", maxFileBytes)
	for name, step := range map[string]Step{
		"not a number": {Click: button, Position: &Position{math.NaN(), 0}},
		"goes nowhere": {Drag: button, By: &Position{}},
		"far away":     {Click: button, Position: &Position{0, 1e9}},
		"no file name": {Upload: button, Files: []string{""}},
		"too large":    {Fill: button, Value: &large},
	} {
		if _, err := Marshal(&Script{Steps: []Step{step}}); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
