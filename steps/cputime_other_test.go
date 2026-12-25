//go:build !unix

package steps

import "time"

var testStart = time.Now()

func cpuTime() time.Duration { return time.Since(testStart) }
