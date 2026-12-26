package testserver

import (
	"fmt"
	"os"
	"regexp"
)

// raceCrash is all that is left of a browser when Go's race detector has failed on a Mac: in the
// new process, before the program of the browser runs in it. A race that the detector finds, a
// browser that cannot start and one that says anything else have other texts.
var raceCrash = regexp.MustCompile(`^(launch: )?the browser ended at start: exit status 66\n` +
	`ThreadSanitizer: CHECK failed: tsan_rtl\.cpp:\d+ "\(\(part\)\) == \(\(part1\)\)" \(0x[0-9a-f]+, 0x[0-9a-f]+\) \(tid=\d+\)$`)

// Launch starts a browser, and again when it was the race detector that ended it.
func Launch[Browser any](start func() (Browser, error)) (Browser, error) {
	for again := 0; ; again++ {
		b, err := start()
		if err == nil || again == 2 || !raceCrash.MatchString(err.Error()) {
			return b, err
		}
		fmt.Fprintln(os.Stderr, "the race detector failed in a new process, so the browser starts again:", err)
	}
}
