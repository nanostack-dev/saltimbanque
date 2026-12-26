package saltimbanque

import (
	"errors"
	"fmt"
	"net"
	"net/url"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
	"github.com/nanostack-dev/saltimbanque/internal/egress"
)

// networkPolicy sends the traffic of a browser or of a context through our own proxy, for the
// options Dialer, Proxy and ClientCertificates.
type networkPolicy struct {
	proxy *egress.Proxy
	chain *egress.Chain // nil without the option Proxy
	certs *egress.Certificates
}

// startPolicy returns the policy of a browser, nil when nothing asks for a proxy of ours. That
// of LaunchPersistent has the certificates of its one context.
func startPolicy(cfg *launchConfig) (*networkPolicy, error) {
	certs, err := newCertificates(cfg.certificates)
	if err != nil {
		return nil, err
	}
	chain, err := cfg.proxy.chain(cfg.lax)
	if err != nil || cfg.dial == nil && chain == nil && certs == nil {
		return nil, err
	}
	return newPolicy(cfg.dial, chain, certs, cfg.lax)
}

// newPolicy starts a proxy of ours. With certificates it checks the servers itself, unless
// lax is set.
func newPolicy(dial DialFunc, chain *egress.Chain, certs *egress.Certificates, lax bool) (*networkPolicy, error) {
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	var intercepts *egress.Interception
	if certs != nil {
		intercepts = &egress.Interception{Certificates: certs, Lax: lax}
	}
	proxy, err := egress.StartChained(egress.DialFunc(dial), chain, intercepts, ErrBlocked)
	if err != nil {
		return nil, err
	}
	return &networkPolicy{proxy, chain, certs}, nil
}

// policyFor returns the policy of a context: that of the browser, unless the context has a
// proxy or certificates of its own. Then it keeps what it does not replace.
func (b *Browser) policyFor(cfg *contextConfig) (*networkPolicy, error) {
	certs, err := newCertificates(cfg.certificates)
	if err != nil || cfg.proxy == nil && certs == nil && b.policy.shown() == nil {
		return b.policy, err
	}
	if _, isHere := b.host.files().(localFiles); !isHere {
		return nil, fmt.Errorf("%w: Proxy and ClientCertificates of a context go through this program, and the browser on the other machine cannot reach it: give a proxy to Serve", ErrUnsupported)
	}
	chain := b.policy.second()
	if cfg.proxy != nil {
		if chain, err = cfg.proxy.chain(cfg.page.IgnoreHTTPSErrors); err != nil {
			return nil, err
		}
	}
	return newPolicy(b.dial, chain, certs, cfg.page.IgnoreHTTPSErrors)
}

// settings returns those of a context with this policy. The browser of one with certificates
// sees only ours, and our proxy checks the others.
func (n *networkPolicy) settings(s driver.Settings) driver.Settings {
	s.IgnoreHTTPSErrors = s.IgnoreHTTPSErrors || n.shown() != nil
	return s
}

// refusal returns the reason why the last connection to the host of address was refused, by
// the dialer or by the second proxy, or nil. The page only sees a proxy error.
func (n *networkPolicy) refusal(address string) error {
	if n == nil {
		return nil
	}
	u, err := url.Parse(address)
	if err != nil {
		return nil //nolint:nilerr // an address that nothing was dialed for
	}
	if err := n.proxy.Failure(serverAddress(u)); errors.Is(err, ErrBlocked) || errors.Is(err, egress.ErrChain) || errors.Is(err, egress.ErrTLS) {
		return trustHint(err)
	}
	return nil
}

// address is that of our proxy, empty without one.
func (n *networkPolicy) address() string {
	if n == nil {
		return ""
	}
	return n.proxy.Addr()
}

// second is the proxy of the option Proxy, nil without one.
func (n *networkPolicy) second() *egress.Chain {
	if n == nil {
		return nil
	}
	return n.chain
}

// shown has the certificates of the option ClientCertificates, nil without any.
func (n *networkPolicy) shown() *egress.Certificates {
	if n == nil {
		return nil
	}
	return n.certs
}

func (n *networkPolicy) close() error {
	if n == nil {
		return nil
	}
	return n.proxy.Close()
}
