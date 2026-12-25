package saltimbanque

import (
	"errors"
	"fmt"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// findBrowser returns the program to start. See Executable for the order.
func findBrowser(c *launchConfig) (path string, err error) {
	if c.executable != "" {
		path, err = driver.Program("the Executable option", c.executable)
	} else {
		path, err = c.kind().Find(c.headed)
	}
	if _, ok := errors.AsType[*driver.PathError](err); ok {
		err = fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	return path, err
}
