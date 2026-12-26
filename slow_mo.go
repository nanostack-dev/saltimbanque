package saltimbanque

import (
	"context"
	"strings"
	"time"
)

// slowed are the actions that SlowMo waits after: those that a person can do, and that change
// what the page shows.
var slowed = map[string]bool{
	"blur": true, "check": true, "clear": true, "click": true, "double click": true, "drag": true, "drag by": true, "drop": true,
	"fill": true, "focus": true, "hover": true, "press": true, "scroll": true, "select": true, "select text": true, "tap": true,
	"type": true, "uncheck": true, "upload": true,
	"key down": true, "key up": true, "insert text": true, "touchscreen tap": true,
	"mouse move": true, "mouse down": true, "mouse up": true, "mouse click": true, "mouse double click": true, "mouse wheel": true,
	"goto": true, "go back": true, "go forward": true, "reload": true,
}

func isSlowed(op string) bool { return slowed[op] || strings.HasPrefix(op, "dispatch ") }

// slowDown waits after the actions of the context.
func (c *BrowserContext) slowDown(d time.Duration) {
	c.observe(&observer{after: func(ctx context.Context, a *action) {
		if !isSlowed(a.op) || a.parent != nil && isSlowed(a.parent.op) {
			return
		}
		_ = pause(ctx, d) // the action itself is over
	}})
}
