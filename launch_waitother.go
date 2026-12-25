//go:build !darwin && !linux

package saltimbanque

import "os"

// waitExit cannot tell the end of a process here without collecting it.
func waitExit(*os.Process) {}
