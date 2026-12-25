package chromium

import (
	"errors"
	"strings"

	"github.com/nanostack-dev/saltimbanque/internal/chromium/cdp"
	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// translate turns an error of the protocol into one of the driver. The session of a frame
// also ends when the frame moves to another process, and then its document has changed.
func translate(err error) error {
	switch {
	case errors.Is(err, cdp.ErrDisconnected):
		return driver.ErrClosed
	case errors.Is(err, cdp.ErrCrashed):
		return driver.ErrCrashed
	case errors.Is(err, cdp.ErrSessionClosed):
		return driver.ErrWorldEnded
	}
	if refused, ok := errors.AsType[*cdp.Error](err); ok {
		return &driver.Refused{Text: refused.Error()}
	}
	return err
}

// settingFailure finds the setting that the browser has refused.
func settingFailure(err error) error {
	refused, ok := errors.AsType[*cdp.Error](err)
	switch {
	case ok && strings.Contains(refused.Message, "Invalid timezone"):
		return &driver.SettingError{Reason: "unknown time zone"}
	case ok && strings.Contains(refused.Message, "locale"):
		return &driver.SettingError{Reason: refused.Message}
	}
	return translate(err)
}

// isRefused reports whether the browser has answered with an error.
func isRefused(err error) bool {
	_, refused := errors.AsType[*cdp.Error](err)
	return refused
}
