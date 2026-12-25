package conformance

import (
	"bufio"
	"bytes"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
)

type process struct {
	pid, parent int
	args        string
}

// processes lists the running processes of this machine, zombies left out. It
// returns nothing on Windows.
func processes(tb testing.TB) []process {
	tb.Helper()
	if runtime.GOOS == "windows" {
		return nil
	}
	if _, err := os.Stat("/proc/self/stat"); err == nil {
		return procFS(tb)
	}
	out, err := exec.Command("ps", "-axo", "pid=,ppid=,stat=,args=").Output()
	if err != nil {
		tb.Fatalf("ps: %v", err)
	}
	var list []process
	lines := bufio.NewScanner(bytes.NewReader(out))
	lines.Buffer(nil, 4<<20)
	for lines.Scan() {
		f := strings.Fields(lines.Text())
		if len(f) < 4 || strings.HasPrefix(f[2], "Z") {
			continue
		}
		pid, _ := strconv.Atoi(f[0])
		parent, _ := strconv.Atoi(f[1])
		list = append(list, process{pid, parent, strings.Join(f[3:], " ")})
	}
	return list
}

func procFS(tb testing.TB) []process {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		tb.Fatal(err)
	}
	var list []process
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		stat, err := os.ReadFile("/proc/" + e.Name() + "/stat")
		if err != nil {
			continue
		}
		// The name in parentheses may hold spaces: read what follows it.
		f := strings.Fields(string(stat[bytes.LastIndexByte(stat, ')')+1:]))
		if len(f) < 2 || f[0] == "Z" {
			continue
		}
		parent, _ := strconv.Atoi(f[1])
		args, _ := os.ReadFile("/proc/" + e.Name() + "/cmdline")
		list = append(list, process{pid, parent, strings.TrimSpace(strings.ReplaceAll(string(args), "\x00", " "))})
	}
	return list
}

// descendants returns the children of a process, their children and so on.
func descendants(list []process, root int) []process {
	children := map[int][]process{}
	for _, p := range list {
		children[p.parent] = append(children[p.parent], p)
	}
	var found []process
	for queue := []int{root}; len(queue) > 0; queue = queue[1:] {
		for _, p := range children[queue[0]] {
			found = append(found, p)
			queue = append(queue, p.pid)
		}
	}
	return found
}

// survivors returns the processes of before that still run. The arguments must
// match too, because the system reuses numbers.
func survivors(tb testing.TB, before []process) []process {
	now := map[int]string{}
	for _, p := range processes(tb) {
		now[p.pid] = p.args
	}
	var left []process
	for _, p := range before {
		if args, ok := now[p.pid]; ok && args == p.args {
			left = append(left, p)
		}
	}
	return left
}

func TestProcessList(t *testing.T) {
	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Skip("no sleep command here")
	}
	all := descendants(processes(t), os.Getpid())
	i := slices.IndexFunc(all, func(p process) bool { return p.pid == cmd.Process.Pid })
	if i < 0 {
		t.Fatalf("the child %d is not in %+v", cmd.Process.Pid, all)
	}
	child := all[i : i+1]
	if len(survivors(t, child)) != 1 {
		t.Error("the running child counts as gone")
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	if left := survivors(t, child); len(left) != 0 {
		t.Errorf("the killed child still counts: %+v", left)
	}
}
