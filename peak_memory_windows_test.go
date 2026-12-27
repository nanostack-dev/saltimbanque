package saltimbanque

import "os/exec"

func peakMemory(cmd *exec.Cmd) (int64, error) { return 0, cmd.Run() }
