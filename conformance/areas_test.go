package conformance

import (
	"maps"
	"path/filepath"
	"testing"

	"github.com/nanostack-dev/saltimbanque"
)

// area is what one part of the library adds to the words of the cases. Each part has a file
// of its own, with a call of register in its init function, and so has its counterpart in
// playwright/. The files of coverage/ and testdata/catalogue/ are read together too.
type area struct {
	commands map[string]func(*runner, *args)
	prefixes map[string]func(*runner, *args) // commands that take another command
	events   map[string]func(*runner, eventFunctions, say) *listener
	native   map[string]func(*testing.T) // cases that need Go

	// options are words of the line "options". Those of launches start a browser of its own;
	// "args" and "own" are in Runner.open.
	options  map[string]func(value string) saltimbanque.ContextOption
	launches map[string]func(value string) saltimbanque.LaunchOption
}

var (
	commands       = map[string]func(*runner, *args){}
	prefixes       = map[string]func(*runner, *args){}
	eventWords     = map[string]func(*runner, eventFunctions, say) *listener{}
	contextOptions = map[string]func(value string) saltimbanque.ContextOption{}
	launchOptions  = map[string]func(value string) saltimbanque.LaunchOption{}
	nativeCases    = map[string]func(*testing.T){}
)

func register(a area) {
	add(commands, a.commands)
	add(prefixes, a.prefixes)
	add(eventWords, a.events)
	add(contextOptions, a.options)
	add(launchOptions, a.launches)
	add(nativeCases, a.native)
}

func add[V any](all, more map[string]V) {
	for name := range more {
		if _, taken := all[name]; taken {
			panic("two areas have a word " + name)
		}
	}
	maps.Copy(all, more)
}

// jsonFiles returns those of a directory. The areas share it, each with a file of its own.
func jsonFiles(tb testing.TB, dir ...string) []string {
	tb.Helper()
	files, err := filepath.Glob(filepath.Join(append(dir, "*.json")...))
	if err != nil || len(files) == 0 {
		tb.Fatalf("no JSON files in %s: %v", filepath.Join(dir...), err)
	}
	return files
}
