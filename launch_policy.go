package saltimbanque

import (
	"errors"
	"net"
	"net/url"

	"github.com/nanostack-dev/saltimbanque/internal/egress"
)

// networkPolicy sends all traffic of a browser through the Dialer option.
type networkPolicy struct{ proxy *egress.Proxy }

func startPolicy(dial DialFunc) (*networkPolicy, error) {
	proxy, err := egress.Start(egress.DialFunc(dial), ErrBlocked)
	if err != nil {
		return nil, err
	}
	return &networkPolicy{proxy}, nil
}

// refusal returns the reason why the last connection to the host of address was
// refused, or nil. The page only sees a proxy error.
func (n *networkPolicy) refusal(address string) error {
	if n == nil {
		return nil
	}
	u, err := url.Parse(address)
	if err != nil {
		return nil //nolint:nilerr // an address that nothing was dialed for
	}
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443", "ws": "80", "wss": "443"}[u.Scheme]
	}
	if err := n.proxy.Failure(net.JoinHostPort(u.Hostname(), port)); errors.Is(err, ErrBlocked) {
		return err
	}
	return nil
}

func (n *networkPolicy) close() error {
	if n == nil {
		return nil
	}
	return n.proxy.Close()
}
