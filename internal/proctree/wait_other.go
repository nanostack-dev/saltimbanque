//go:build !darwin && !linux

package proctree

import "os"

// WaitExit cannot tell the end of a process here without collecting it.
func WaitExit(*os.Process) {}
