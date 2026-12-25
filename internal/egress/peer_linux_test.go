package egress

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
)

const strangerVariable = "SALTIMBANQUE_TEST_PROXY"

// TestMain also plays another user of the machine: see TestOtherUser.
func TestMain(m *testing.M) {
	addr := os.Getenv(strangerVariable)
	if addr == "" {
		os.Exit(m.Run())
	}
	c := http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(&url.URL{Scheme: "http", Host: addr})}}
	res, err := c.Get("http://a.test/")
	if err != nil {
		fmt.Print(err)
		return
	}
	res.Body.Close()
	fmt.Print(res.Status)
}

func TestOtherUser(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("only root can start a program as another user")
	}
	p, n := start(t, map[string]string{"a.test:80": site(t, func(http.ResponseWriter, *http.Request) {})})
	for uid, want := range map[uint32]string{0: "200", 65534: "403"} {
		cmd := exec.Command(os.Args[0])
		cmd.Env = []string{strangerVariable + "=" + p.Addr()}
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uid, Gid: uid}}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(string(out), want) {
			t.Errorf("user %d got %s, want %s", uid, out, want)
		}
	}
	if d := n.requests(); len(d) != 1 {
		t.Errorf("dialed %v", d)
	}
}
