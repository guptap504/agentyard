//go:build e2e

package daemon

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/guptap504/agentyard/internal/swapproxy"
)

// The end-to-end tests' daemon (go build -tags e2e; never a release) reaches
// every model provider at $AGENTYARD_E2E_PROVIDERS, an address of this
// machine where a stand-in plays them all (internal/harness/mockmodel/front),
// and trusts only $AGENTYARD_E2E_CA there. So a fake login takes the whole
// real way (projected, a placeholder in the agent, swapped by the proxy) and
// nothing asks a real provider, whatever goes wrong.
func init() {
	at := os.Getenv("AGENTYARD_E2E_PROVIDERS")
	if at == "" {
		return
	}
	roots := x509.NewCertPool()
	if b, err := os.ReadFile(os.Getenv("AGENTYARD_E2E_CA")); err != nil || !roots.AppendCertsFromPEM(b) {
		panic("AGENTYARD_E2E_PROVIDERS needs its CA in AGENTYARD_E2E_CA")
	}
	dial := func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, network, at)
	}
	providers = func(o *swapproxy.Options) { o.Dial, o.RootCAs = dial, roots }
	providerDial = dial
	directClient = func() *http.Client {
		return &http.Client{Transport: &http.Transport{DialContext: dial, TLSClientConfig: &tls.Config{RootCAs: roots}, ForceAttemptHTTP2: true}, Timeout: time.Minute}
	}
}
