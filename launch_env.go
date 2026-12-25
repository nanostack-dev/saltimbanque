package saltimbanque

import (
	"os"
	"slices"
	"strings"
)

var keptVariables = []string{
	"PATH", "HOME", "TMPDIR", "LANG", "LANGUAGE", "TZ", "DISPLAY",
	"FONTCONFIG_PATH", "FONTCONFIG_FILE", "FONTCONFIG_SYSROOT", "XDG_CACHE_HOME",
	// Windows programs do not start without these.
	"SYSTEMROOT", "SYSTEMDRIVE", "WINDIR", "TEMP", "TMP", "USERPROFILE", "LOCALAPPDATA", "APPDATA",
	"PROGRAMDATA", "PROGRAMFILES", "PROGRAMFILES(X86)", "COMSPEC", "PATHEXT", "NUMBER_OF_PROCESSORS", "PROCESSOR_ARCHITECTURE",
}

// A window needs the way to its display server.
var windowVariables = []string{"XAUTHORITY", "WAYLAND_DISPLAY", "XDG_RUNTIME_DIR", "XDG_SESSION_TYPE", "DBUS_SESSION_BUS_ADDRESS"}

// browserEnv passes on only what a browser needs: the environment of a program
// often holds credentials, and pages run in this process tree.
func browserEnv(c *launchConfig) []string {
	if c.env != nil {
		return c.env
	}
	kept := keptVariables
	if c.headed {
		kept = append(slices.Clone(kept), windowVariables...)
	}
	env := []string{} // not nil: exec would pass on everything
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		name = strings.ToUpper(name)
		if slices.Contains(kept, name) || strings.HasPrefix(name, "LC_") {
			env = append(env, kv)
		}
	}
	return env
}
