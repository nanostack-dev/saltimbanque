package install

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Check starts the browser once to see that the system has the libraries it needs.
func Check(ctx context.Context, path string) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--version")
	cmd.WaitDelay = time.Second
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	text := strings.TrimSpace(string(out))
	if strings.Contains(text, "error while loading shared libraries") {
		return fmt.Errorf("the browser is installed, but the system misses a library: %s\nthe packages it needs on Debian and Ubuntu are listed in %s", text, filepath.Join(filepath.Dir(path), "deb.deps"))
	}
	return fmt.Errorf("the browser is installed, but does not start: %w\n%s", err, text)
}
