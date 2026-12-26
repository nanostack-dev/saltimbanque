package saltimbanque

import (
	"errors"
	"fmt"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// ExecutablePath returns the program that Launch would start with these options.
//
//saltimbanquetest:plain
func ExecutablePath(opts ...LaunchOption) (string, error) {
	var cfg launchConfig
	for _, o := range opts {
		o.applyLaunch(&cfg)
	}
	path, err := "", cfg.checkBrowser()
	if err == nil {
		path, err = findBrowser(&cfg)
	}
	if err != nil {
		return "", launchError("find the browser", err)
	}
	return path, nil
}

// findBrowser returns the program to start. See Executable for the order.
func findBrowser(c *launchConfig) (path string, err error) {
	if c.executable != "" && c.chromium.Channel != "" {
		return "", fmt.Errorf("%w: use the option Executable or a Channel, not both", ErrInvalid)
	}
	if c.executable != "" {
		path, err = driver.Program("the Executable option", c.executable)
	} else {
		path, err = c.kind().Find(c.headed, c.chromium.Channel)
	}
	if _, ok := errors.AsType[*driver.PathError](err); ok {
		err = fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	return path, err
}
