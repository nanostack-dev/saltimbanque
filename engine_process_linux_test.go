package saltimbanque

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/proctree"
)

// zombies lists children of this process that nobody has collected.
func zombies(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob("/proc/[0-9]*/stat")
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			continue // it has ended
		}
		end := strings.LastIndex(string(raw), ")")
		fields := strings.Fields(string(raw)[end+1:])
		if fields[0] == "Z" && fields[1] == strconv.Itoa(os.Getpid()) {
			found = append(found, string(raw)[:end+1])
		}
	}
	return found
}

// In a container without an init process this program is process 1 and inherits
// the helpers of the browser. A "subreaper" inherits them in the same way.
func TestHelpersAreCollected(t *testing.T) {
	const setChildSubreaper = 36
	subreaper := func(on uintptr) {
		if _, _, errno := syscall.RawSyscall(syscall.SYS_PRCTL, setChildSubreaper, on, 0); errno != 0 {
			t.Skip("no subreaper: ", errno)
		}
	}
	subreaper(1)
	defer subreaper(0)
	other := exec.Command("sh", "-c", "exit 7") // a child of the program, which it collects itself
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	for i := range 6 {
		b, err := launchTest(testContext(t))
		if err != nil {
			t.Fatal(err)
		}
		content(t, pageOf(t, b), "<p>x")
		if i%2 == 0 {
			proctree.Kill(processOf(b).cmd.Process)
		}
		if err := b.Close(); err != nil {
			t.Error(err)
		}
	}
	left := zombies(t)
	mine := slices.DeleteFunc(slices.Clone(left), func(z string) bool { return strings.Contains(z, "(chrome_crashpad)") })
	// The two crash handlers of the last full Chromium wait for the next one to end.
	if len(mine) != 1 || !strings.Contains(mine[0], "(sh)") || len(left) > 3 {
		t.Errorf("zombies: %q, want only the one of the program", left)
	}
	if err := other.Wait(); err == nil || other.ProcessState.ExitCode() != 7 {
		t.Errorf("the child of the program: %v", err)
	}
}

// WebRTC can ask the local network for a name, with multicast DNS. With the Dialer
// option nobody there may hear of it.
func TestNamesStayInside(t *testing.T) {
	group := &net.UDPAddr{IP: net.IPv4(224, 0, 0, 251), Port: 5353}
	l, err := net.ListenMulticastUDP("udp4", nil, group)
	if err != nil {
		t.Skip("no multicast on this machine: ", err)
	}
	defer l.Close()
	heard := make(chan string, 1000)
	go func() {
		buf := make([]byte, 9000)
		for {
			n, _, err := l.ReadFrom(buf)
			if err != nil {
				return
			}
			heard <- string(buf[:n])
		}
	}()
	// until returns whether a packet with one of these texts comes.
	until := func(limit time.Duration, texts ...string) bool {
		timeout := time.After(limit)
		for {
			select {
			case packet := <-heard:
				if slices.ContainsFunc(texts, func(s string) bool { return strings.Contains(packet, s) }) {
					return true
				}
			case <-timeout:
				return false
			}
		}
	}
	probe, err := net.DialUDP("udp4", nil, group)
	if err == nil {
		defer probe.Close()
		_, err = probe.Write([]byte("probe"))
	}
	if err != nil || !until(time.Second, "probe") {
		t.Skip("no multicast on this machine: ", err)
	}

	s := startServer(t)
	b := launchBrowser(t, Dialer(func(ctx context.Context, network, addr string) (net.Conn, error) {
		if "http://"+addr != s.Prefix {
			return nil, ErrBlocked
		}
		return new(net.Dialer).DialContext(ctx, network, addr)
	}))
	p := pageOf(t, b)
	openAt(t, p, s.Prefix+"/empty.html")
	script[any](t, p, `async () => {
		const servers = [{ urls: ['stun:secret.local:3478', 'turn:secret.local:3478'], username: 'a', credential: 'b' }];
		const a = window.a = new RTCPeerConnection({ iceServers: servers }), b = window.b = new RTCPeerConnection();
		a.createDataChannel('x');
		await a.setLocalDescription(await a.createOffer());
		await b.setRemoteDescription(a.localDescription);
		await b.setLocalDescription(await b.createAnswer());
		await a.setRemoteDescription(b.localDescription);
		for (const kind of ['udp 2130706431 secret.local 9999 typ host', 'tcp 1518280447 secret.local 9998 typ host tcptype passive'])
			await a.addIceCandidate({ candidate: 'candidate:1 1 ' + kind, sdpMid: '0', sdpMLineIndex: 0 });
	}`)
	if until(2*time.Second, "secret", "NOTFOUND") {
		t.Error("the local network got a question")
	}
}
