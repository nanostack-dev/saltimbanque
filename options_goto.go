package saltimbanque

import "fmt"

// WaitUntil names the moment Goto waits for.
type WaitUntil string

const (
	Load             WaitUntil = "load" // default
	DOMContentLoaded WaitUntil = "domcontentloaded"
	Commit           WaitUntil = "commit"
)

type gotoConfig struct {
	until    WaitUntil
	referer  string
	keepBody bool

	needsEntry bool // GoBack and GoForward fail when there is none
}

func newGotoConfig(opts []GotoOption) (gotoConfig, error) {
	cfg := gotoConfig{until: Load}
	for _, o := range opts {
		o.applyGoto(&cfg)
	}
	return cfg, checkWaitUntil(cfg.until)
}

// onlyUntil is newGotoConfig for a method that sends no request of its own.
func onlyUntil(method string, opts []GotoOption) (gotoConfig, error) {
	cfg, err := newGotoConfig(opts)
	if err == nil && (cfg.keepBody || cfg.referer != "") {
		err = fmt.Errorf("%w: of the options only Until works with %s", ErrInvalid, method)
	}
	return cfg, err
}

func checkWaitUntil(w WaitUntil) error {
	switch w {
	case Load, DOMContentLoaded, Commit:
		return nil
	}
	return fmt.Errorf("%w: unknown load state %q", ErrInvalid, w)
}

// GotoOption configures a navigation.
type GotoOption interface{ applyGoto(*gotoConfig) }

type gotoOption func(*gotoConfig)

func (o gotoOption) applyGoto(c *gotoConfig) { o(c) }

// Until chooses the moment to wait for.
func Until(w WaitUntil) GotoOption { return gotoOption(func(c *gotoConfig) { c.until = w }) }

// KeepBody keeps the content of the document for Body, Text and JSON of the Response.
func KeepBody() GotoOption { return gotoOption(func(c *gotoConfig) { c.keepBody = true }) }

// Referer sets the Referer header of a Goto.
func Referer(url string) GotoOption { return gotoOption(func(c *gotoConfig) { c.referer = url }) }
