package conformance

import (
	"strings"

	"github.com/nanostack-dev/saltimbanque"
	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

func init() {
	register(area{
		commands: map[string]func(*runner, *args){
			// cert-server [WORD+WORD] starts a server that asks for a certificate, see
			// testserver.Certified. {CERTS} is its address then.
			"cert-server": func(r *runner, a *args) {
				port, err := r.server.Certified(strings.FieldsFunc(a.rest(), func(r rune) bool { return r == '+' })...)
				check(err)
				r.vars["CERTS"], r.vars["CERTS_HOST"] = "https://localhost:"+port, "localhost:"+port
			},
		},
		options: map[string]func(string) saltimbanque.ContextOption{
			// certificates={"ORIGIN": "alice"}
			"certificates": func(value string) saltimbanque.ContextOption {
				return saltimbanque.ClientCertificates(certificatesOf(parseJSON(value))...)
			},
		},
	})
}

func certificatesOf(value any) []saltimbanque.ClientCertificate {
	var list []saltimbanque.ClientCertificate
	for origin, name := range value.(map[string]any) {
		cert, key, err := testserver.ClientCert(name.(string))
		check(err)
		list = append(list, saltimbanque.ClientCertificate{Origin: origin, Cert: cert, Key: key})
	}
	return list
}
