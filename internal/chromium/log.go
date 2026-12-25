package chromium

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/url"

	"github.com/nanostack-dev/saltimbanque/internal/chromium/cdp"
)

// Messages whose content the log shows. They hold ids, sizes and addresses, and an
// address is cut to its host. Of all others it shows only the name and the size.
var harmlessMessages = map[string]bool{
	"Page.navigate": true, "Page.reload": true, "Page.frameRequestedNavigation": true, "Page.navigatedWithinDocument": true,
	"Page.lifecycleEvent": true, "Page.frameDetached": true, "Page.captureScreenshot": true,
	"Target.createTarget": true, "Target.closeTarget": true, "Target.detachedFromTarget": true,
	"Browser.cancelDownload": true, "Browser.downloadProgress": true, "Emulation.setDeviceMetricsOverride": true,
}

const loggedParams = 500

// tracer returns the debug log of the protocol, or nil without a logger.
func tracer(logger *slog.Logger) func(cdp.Record) {
	if logger == nil {
		return nil
	}
	return func(r cdp.Record) {
		ctx := context.Background()
		if !logger.Enabled(ctx, slog.LevelDebug) {
			return
		}
		attrs := []slog.Attr{slog.String("method", r.Method), slog.Int("bytes", r.Size)}
		if r.Session != "" {
			attrs = append(attrs, slog.String("session", r.Session))
		}
		if r.ID != 0 {
			attrs = append(attrs, slog.Int64("id", r.ID))
		}
		if r.Waited {
			attrs = append(attrs, slog.Bool("waited", true))
		}
		if r.Took != 0 {
			attrs = append(attrs, slog.Duration("took", r.Took))
		}
		if r.Err != nil {
			attrs = append(attrs, slog.String("error", r.Err.Error()))
		}
		if len(r.Params) > 0 && harmlessMessages[r.Method] {
			attrs = append(attrs, slog.String("params", harmlessParams(r.Params)))
		}
		logger.LogAttrs(ctx, slog.LevelDebug, "cdp "+r.Direction, attrs...)
	}
}

// harmlessParams returns the parameters without the parts of addresses that can
// hold a secret.
func harmlessParams(raw json.RawMessage) string {
	args := decode[map[string]any](raw)
	for _, name := range []string{"url", "referrer"} {
		if address, ok := args[name].(string); ok {
			args[name] = plainAddress(address)
		}
	}
	text, err := json.Marshal(args)
	if err != nil {
		return ""
	}
	return string(text[:min(len(text), loggedParams)])
}

// plainAddress keeps the scheme and the host of an address, and only the scheme of
// one without a host, such as data:. Links to sign in have their secret in the path.
func plainAddress(address string) string {
	u, err := url.Parse(address)
	switch {
	case err != nil:
		return "(not an address)"
	case u.Host == "":
		return u.Scheme + ":"
	}
	return u.Scheme + "://" + u.Host
}
