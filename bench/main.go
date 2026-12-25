// Command bench measures saltimbanque: how long whole scenarios and single actions take,
// and how much memory pages cost. run.sh repeats it in Docker, in turn with Playwright or
// with another version of saltimbanque:
//
//	bench/run.sh                  10 rounds beside Playwright
//	bench/run.sh -n 5 -base main  5 rounds beside the version of a branch, a tag or a commit
//
// Compare only numbers of one run: they depend on the machine and on what else it does.
//
//	bench serve               serve the pages until standard input ends
//	bench run MEASURE         run one measure and print "MEASURE NUMBER UNIT"
//	bench floor MEASURE       the same work with raw commands and no checks, see floor.go
//	bench meter COMMAND...    run a command and add its largest memory, without and in the browser
//	bench table               read what the drivers print, and print the medians
//
// A measure is a scenario of scenarios.json, "clicks", "fills" or "pages-N".
//
// All drivers start the same browser with the same extra switch, viewport and pages, take
// turns, and measure the same steps. When the time is taken, each prints "MEASURE state
// JSON": what outcomeJS finds in the page. The table fails when two of them differ, so no
// driver is faster because it did less.
package main

import (
	"bufio"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/nanostack-dev/saltimbanque"
	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

//go:embed pages
var pages embed.FS

//go:embed scenarios.json
var scenarios []byte

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "bench:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	switch {
	case len(args) == 1 && args[0] == "serve":
		return serve()
	case len(args) == 2 && args[0] == "run":
		return measure(ctx, args[1])
	case len(args) == 2 && args[0] == "floor":
		return floor(ctx, args[1])
	case len(args) > 1 && args[0] == "meter":
		return meter(args[1:])
	case len(args) == 1 && args[0] == "table":
		return table(os.Stdin, os.Stdout)
	}
	return errors.New("usage: bench serve | run MEASURE | floor MEASURE | meter COMMAND... | table")
}

// serve prints the addresses of its two sites, which are the environment of the others.
func serve() error {
	s, err := testserver.New()
	if err != nil {
		return err
	}
	defer s.Close()
	files, err := pages.ReadDir("pages")
	if err != nil {
		return err
	}
	for _, f := range files {
		text, err := pages.ReadFile("pages/" + f.Name())
		if err != nil {
			return err
		}
		s.Handle("/"+strings.TrimSuffix(f.Name(), path.Ext(f.Name())), testserver.Route{
			Header: map[string]string{"Content-Type": "text/html"},
			Body:   strings.ReplaceAll(string(text), "{CROSS}", s.Cross),
		})
	}
	fmt.Printf("BENCH_PREFIX=%s\n", s.Prefix)
	_, err = io.Copy(io.Discard, os.Stdin)
	return err
}

// countJS counts the events that the page gets from now on.
//
//go:embed count.js
var countJS string

type step struct{ Do, URL, Frame, Selector, Value string }

// switches are the same for all drivers. SWITCHES adds more, to try them.
func switches() []string {
	return append([]string{"--site-per-process"}, strings.Fields(os.Getenv("SWITCHES"))...)
}

func measure(ctx context.Context, name string) error {
	prefix := os.Getenv("BENCH_PREFIX")
	if prefix == "" {
		return errors.New("BENCH_PREFIX is not set: start \"bench serve\" and copy what it prints")
	}
	b, err := saltimbanque.Launch(ctx, saltimbanque.WithChromium(saltimbanque.ChromiumOptions{Args: switches()}))
	if err != nil {
		return err
	}
	defer b.Close()
	if n, ok := strings.CutPrefix(name, "pages-"); ok {
		return openPages(ctx, b, prefix, n)
	}
	if n, ok := strings.CutPrefix(name, "tests-"); ok {
		return runTests(n, func(name string, shows bool) error {
			p, err := b.NewPage(ctx)
			if err != nil {
				return err
			}
			if err := scenario(ctx, p, prefix, "form"); err != nil {
				return err
			}
			if shows {
				if err := outcome(ctx, p, name); err != nil {
					return err
				}
			}
			return p.Close()
		})
	}
	p, err := b.NewPage(ctx)
	if err != nil {
		return err
	}
	switch name {
	case "clicks":
		return repeat(ctx, p, prefix, name, 1000, func(int) error { return p.Locator("#agree").Click(ctx) })
	case "fills":
		return repeat(ctx, p, prefix, name, 200, func(i int) error { return p.Locator("#name").Fill(ctx, strconv.Itoa(i)) })
	}
	start := time.Now()
	if err := scenario(ctx, p, prefix, name); err != nil {
		return err
	}
	report(name, time.Since(start))
	return outcome(ctx, p, name)
}

func stepsOf(name string) ([]step, error) {
	var all map[string][]step
	if err := json.Unmarshal(scenarios, &all); err != nil {
		return nil, err
	}
	if all[name] == nil {
		return nil, fmt.Errorf("no measure %q", name)
	}
	return all[name], nil
}

func scenario(ctx context.Context, p *saltimbanque.Page, prefix, name string) error {
	steps, err := stepsOf(name)
	if err != nil {
		return err
	}
	for i, s := range steps {
		if err := s.run(ctx, p, prefix); err != nil {
			return fmt.Errorf("%s, step %d: %w", name, i+1, err)
		}
	}
	return nil
}

// outcomeJS returns the state of a page and of the iframe that a scenario used.
//
//go:embed outcome.js
var outcomeJS string

// outcome prints the state of a page after its steps.
func outcome(ctx context.Context, p *saltimbanque.Page, name string) error {
	var in interface {
		Evaluate(ctx context.Context, js string, out any, args ...any) error
	} = p
	if name == "iframe" {
		in = p.FrameLocator("iframe").Locator("html")
	}
	var state string
	if err := in.Evaluate(ctx, outcomeJS, &state); err != nil {
		return err
	}
	printState(name, state)
	return nil
}

func printState(name, state string) { fmt.Printf("%s state %s\n", name, state) }

func report(name string, took time.Duration) {
	fmt.Printf("%s %.1f ms\n", name, float64(took.Microseconds())/1000)
}

func (s step) run(ctx context.Context, p *saltimbanque.Page, prefix string) error {
	var in saltimbanque.Finder = p
	if s.Frame != "" {
		in = p.FrameLocator(s.Frame)
	}
	switch s.Do {
	case "goto":
		_, err := p.Goto(ctx, strings.ReplaceAll(s.URL, "{PREFIX}", prefix))
		return err
	case "click":
		return in.Locator(s.Selector).Click(ctx)
	case "fill":
		return in.Locator(s.Selector).Fill(ctx, s.Value)
	case "expect":
		return saltimbanque.Expect(in.Locator(s.Selector)).ToBeVisible(ctx)
	}
	return fmt.Errorf("unknown step %q", s.Do)
}

func repeat(ctx context.Context, p *saltimbanque.Page, prefix, name string, times int, action func(int) error) error {
	if _, err := p.Goto(ctx, prefix+"/form"); err != nil {
		return err
	}
	if err := action(0); err != nil { // the first one loads our script
		return err
	}
	if err := p.Evaluate(ctx, countJS, nil); err != nil {
		return err
	}
	start := time.Now()
	for i := range times {
		if err := action(i); err != nil {
			return err
		}
	}
	report(name, time.Since(start))
	return outcome(ctx, p, name)
}

// openPages opens pages and keeps them for a second, so that meter sees them.
func openPages(ctx context.Context, b *saltimbanque.Browser, prefix, count string) error {
	n, err := strconv.Atoi(count)
	if err != nil {
		return err
	}
	start := time.Now()
	var last *saltimbanque.Page
	for range n {
		p, err := b.NewPage(ctx)
		if err != nil {
			return err
		}
		if _, err := p.Goto(ctx, prefix+"/react"); err != nil {
			return err
		}
		last = p
	}
	report("pages-"+count, time.Since(start))
	time.Sleep(time.Second)
	return outcome(ctx, last, "pages-"+count)
}

// testCount is how many tests runTests runs, whatever the number of workers.
const testCount = 96

// runTests runs the form scenario as a test suite does: one browser, a fresh context for
// each test, and some workers side by side. The first and the last test show their page.
func runTests(workers string, test func(name string, shows bool) error) error {
	n, err := strconv.Atoi(workers)
	if err != nil {
		return err
	}
	name := "tests-" + workers
	left := make(chan int, testCount)
	for i := range testCount {
		left <- i
	}
	close(left)
	failed := make([]error, n)
	start := time.Now()
	var all sync.WaitGroup
	for w := range n {
		all.Go(func() {
			for i := range left {
				if failed[w] = test(name, i == 0 || i == testCount-1); failed[w] != nil {
					return
				}
			}
		})
	}
	all.Wait()
	fmt.Printf("%s %.0f per_minute\n", name, testCount/time.Since(start).Minutes())
	return errors.Join(failed...)
}

// meter samples the memory of everything that the command starts. A page that several
// processes share counts for each with its part (PSS).
func meter(command []string) error {
	cmd := exec.Command(command[0], command[1:]...)
	cmd.Stderr = os.Stderr
	var out strings.Builder
	cmd.Stdout = &out
	before := processes()
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	own, browser := 0, 0
	for {
		select {
		case err := <-done:
			fmt.Print(out.String())
			name, _, _ := strings.Cut(out.String(), " ")
			fmt.Printf("%s:own %.1f MB\n%s:browser %.1f MB\n", name, float64(own)/1024, name, float64(browser)/1024)
			return err
		case <-time.After(50 * time.Millisecond):
		}
		ownNow, browserNow := 0, 0
		for _, dir := range processes() {
			if slices.Contains(before, dir) {
				continue
			}
			if line, _ := os.ReadFile(dir + "/cmdline"); strings.Contains(string(line), "headless") {
				browserNow += proportionalSize(dir)
			} else {
				ownNow += proportionalSize(dir)
			}
		}
		own, browser = max(own, ownNow), max(browser, browserNow)
	}
}

func processes() []string {
	list, _ := filepath.Glob("/proc/[0-9]*") // the pattern is right
	return list
}

// proportionalSize returns kilobytes, and zero for a process that has ended.
func proportionalSize(dir string) int {
	text, _ := os.ReadFile(dir + "/smaps_rollup")
	for line := range strings.Lines(string(text)) {
		if value, ok := strings.CutPrefix(line, "Pss:"); ok {
			n, _ := strconv.Atoi(strings.Fields(value)[0])
			return n
		}
	}
	return 0
}

// table prints one line for each measure and one column for each driver.
func table(in io.Reader, out io.Writer) error {
	values := map[[2]string][]float64{}
	units := map[string]string{}
	var drivers, measures []string
	states := map[string]string{} // of each measure
	var differ error
	lines := bufio.NewScanner(in)
	for lines.Scan() {
		if words := strings.SplitN(lines.Text(), " ", 4); len(words) == 4 && words[2] == "state" {
			name, state := words[1], words[3]
			if first, seen := states[name]; seen && first != state {
				differ = errors.Join(differ, fmt.Errorf("%s: %s left the page as %s, and another run as %s", name, words[0], state, first))
			} else {
				states[name] = state
			}
			continue
		}
		var driver, name, unit string
		var value float64
		if n, _ := fmt.Sscan(lines.Text(), &driver, &name, &value, &unit); n != 4 {
			fmt.Fprintln(out, lines.Text()) // an error of a driver
			continue
		}
		if !slices.Contains(drivers, driver) {
			drivers = append(drivers, driver)
		}
		if units[name] == "" {
			measures, units[name] = append(measures, name), unit
		}
		values[[2]string{driver, name}] = append(values[[2]string{driver, name}], value)
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprintf(w, "median (least to most)\t%s\t\n", strings.Join(drivers, "\t"))
	for _, name := range measures {
		fmt.Fprintf(w, "%s, %s\t", name, units[name])
		for _, driver := range drivers {
			v := values[[2]string{driver, name}]
			if len(v) == 0 {
				fmt.Fprint(w, "-\t")
				continue
			}
			slices.Sort(v)
			middle := (v[(len(v)-1)/2] + v[len(v)/2]) / 2
			fmt.Fprintf(w, "%.1f (%.1f to %.1f)\t", middle, v[0], v[len(v)-1])
		}
		fmt.Fprintln(w)
	}
	return errors.Join(lines.Err(), w.Flush(), differ)
}
