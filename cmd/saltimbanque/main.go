// Command saltimbanque installs the browser and runs step files.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime"
	"runtime/debug"
	"syscall"

	"github.com/nanostack-dev/saltimbanque"
	"github.com/nanostack-dev/saltimbanque/internal/install"
)

// Exit codes.
const (
	exitPassed = 0
	exitFailed = 1 // a step failed, or check found a mistake
	exitCannot = 2 // the command could not do its work
)

const usage = `saltimbanque drives a browser. It waits and checks like Playwright, without Node.js.

  saltimbanque install [--headed]    download the tested browser; with --headed the one
                                     that has a window
  saltimbanque run FILE [options]    run a step file in a browser
  saltimbanque check FILE...         check step files without a browser
  saltimbanque version               print versions

Options of run:
  --input NAME=VALUE            value of {{NAME}} in the file; repeat for more
  --secret-env NAME             take {{NAME}} from the environment variable NAME and
                                keep it out of all output; [NAME=]VARIABLE names both
  --file NAME=PATH              the file that an upload step calls NAME
  --out DIRECTORY               save screenshots, downloads and the video that the file asks
                                for, and a picture of a failure
  --trace FILE                  record each step with the page before and after it; look at
                                it with: npx playwright show-trace FILE
  --video FILE.mp4              film the page; .webm and .gif need ffmpeg
  --video-with-secrets          also when the script has a secret, which a video cannot cover
  --json                        print the result as JSON
  --headed                      show the browser window
  --browser NAME                use this browser: ` + string(saltimbanque.Chromium) + `

FILE can be - for standard input.
Exit codes: 0 passed, 1 failed, 2 could not run.
`

// app holds what a command needs from its surroundings.
type app struct {
	in       io.Reader
	out, err io.Writer
	getenv   func(string) (string, bool)
	terminal bool // err is a terminal
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	info, err := os.Stderr.Stat()
	a := &app{
		in: os.Stdin, out: os.Stdout, err: os.Stderr, getenv: os.LookupEnv,
		terminal: err == nil && info.Mode()&os.ModeCharDevice != 0,
	}
	code := a.run(ctx, os.Args[1:])
	stop()
	os.Exit(code)
}

func (a *app) run(ctx context.Context, args []string) int {
	if len(args) == 0 {
		fmt.Fprint(a.err, usage)
		return exitCannot
	}
	switch name, rest := args[0], args[1:]; name {
	case "install":
		return a.install(ctx, rest)
	case "run":
		return a.runScript(ctx, rest)
	case "check":
		return a.check(rest)
	case "version", "--version":
		return a.version(rest)
	case "help", "-h", "-help", "--help":
		fmt.Fprint(a.out, usage)
		return exitPassed
	default:
		return a.misuse(fmt.Errorf("unknown command %q", name))
	}
}

func (a *app) misuse(err error) int {
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(a.out, usage)
		return exitPassed
	}
	fmt.Fprintf(a.err, "saltimbanque: %v\nRun \"saltimbanque help\" for the commands and options.\n", err)
	return exitCannot
}

func (a *app) cannot(err error) int {
	fmt.Fprintf(a.err, "saltimbanque: %s\n", printable(err.Error()))
	return exitCannot
}

// parse reads options before and after the other arguments.
func parse(flags *flag.FlagSet, args []string) ([]string, error) {
	flags.SetOutput(io.Discard)
	var others []string
	for {
		if err := flags.Parse(args); err != nil {
			return nil, err
		}
		rest := flags.Args()
		if len(rest) == 0 {
			return others, nil
		}
		if used := len(args) - len(rest); used > 0 && args[used-1] == "--" {
			return append(others, rest...), nil
		}
		others, args = append(others, rest[0]), rest[1:]
	}
}

func noArguments(command string, args []string) error {
	others, err := parse(flag.NewFlagSet(command, flag.ContinueOnError), args)
	if err == nil && len(others) > 0 {
		err = fmt.Errorf("%s takes no arguments", command)
	}
	return err
}

func (a *app) version(args []string) int {
	if err := noArguments("version", args); err != nil {
		return a.misuse(err)
	}
	version := "(devel)"
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		version = info.Main.Version
	}
	fmt.Fprintf(a.out, "saltimbanque %s\n%s %s/%s\n%s for \"saltimbanque install\"\n", version, runtime.Version(), runtime.GOOS, runtime.GOARCH, install.Name)
	return exitPassed
}

func (a *app) install(ctx context.Context, args []string) int {
	flags := flag.NewFlagSet("install", flag.ContinueOnError)
	headed := flags.Bool("headed", false, "")
	others, err := parse(flags, args)
	if err == nil && len(others) > 0 {
		err = errors.New("install takes no arguments, only --headed")
	}
	if err != nil {
		return a.misuse(err)
	}
	path, downloaded, err := install.Install(ctx, *headed, a.progress())
	if a.terminal {
		fmt.Fprint(a.err, "\r\033[K")
	}
	if err != nil {
		return a.cannot(err)
	}
	verb := "Already installed"
	if downloaded {
		verb = "Installed"
	}
	fmt.Fprintf(a.err, "%s: %s\n", verb, install.Name)
	fmt.Fprintln(a.out, path)
	if err := install.Check(ctx, path); err != nil {
		return a.cannot(err)
	}
	return exitPassed
}

func (a *app) progress() install.Progress {
	shown := int64(-1)
	return func(done, total int64) {
		if shown < 0 && !a.terminal {
			fmt.Fprintf(a.err, "Downloading %s, %d MB\n", install.Name, total>>20)
		}
		if total <= 0 {
			shown = 0
			return
		}
		if percent := done * 100 / total; percent != shown {
			shown = percent
			if a.terminal {
				fmt.Fprintf(a.err, "\rDownloading %s, %d MB: %d %%", install.Name, total>>20, percent)
			}
		}
	}
}
