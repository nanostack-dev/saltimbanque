package chromium

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/nanostack-dev/saltimbanque/internal/chromium/cdp"
	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// A large script is encoded once and by hand. The command must be the one that the encoder
// makes of a small script.
func TestLargeScript(t *testing.T) {
	w := &World{unique: `a"b`, large: &largeScripts{}}
	for _, text := range []string{"a", "b <&> \"\\\n\u2028é"} {
		source := strings.Repeat(text, largeScript)
		for _, waits := range []bool{true, false} {
			_, args := w.command(driver.Call{Source: source, Keep: !waits}, waits)
			raw := []byte(args.(cdp.Encoded))
			var got evaluateParams
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatal(err)
			}
			want := evaluateParams{Expression: source, UniqueContextID: `a"b`, ReturnByValue: waits, AwaitPromise: waits, UserGesture: waits}
			if got != want {
				t.Errorf("waits %t: the command differs", waits)
			}
		}
	}
}
