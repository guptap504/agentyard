//go:build e2e

package daemon

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/driver/smolvm"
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
	smolvm.TestHook = func(args, env []string) ([]string, []string) {
		return vmToStandIn(args, at, os.Getenv("AGENTYARD_E2E_CA")), slices.DeleteFunc(env, func(kv string) bool {
			k, _, _ := strings.Cut(kv, "=")
			return strings.HasSuffix(strings.ToLower(k), "_proxy") // smolvm takes them for its VMs, which can't reach this loopback by its name
		})
	}
	directClient = func() *http.Client {
		return &http.Client{Transport: &http.Transport{DialContext: dial, TLSClientConfig: &tls.Config{RootCAs: roots}, ForceAttemptHTTP2: true}, Timeout: time.Minute}
	}
}

// vmToStandIn gives an agent's VM the stand-in for its proxy and closes
// every other way out: its hosts and its credentials' are the real
// providers. A template's build has no list of hosts and stays as it is; it
// has no login, and asks no model.
func vmToStandIn(args []string, at, ca string) []string {
	if len(args) < 2 || args[0] != "machine" || args[1] != "create" || !slices.Contains(args, "--allow-host") {
		return args
	}
	note := func(flag, v string) {
		if f, err := os.OpenFile(filepath.Join(os.Getenv("AGENTYARD_HOME"), "e2e-vm"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			fmt.Fprintln(f, flag, v)
			f.Close()
		}
	}
	var out []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--allow-host": // noted, as it was asked for
			note(args[i], args[i+1])
			i++
			continue
		case "--credential", "--secret-file": // which file a placeholder stands for: paths, no secret
			note(args[i], args[i+1])
		}
		out = append(out, args[i])
	}
	_, port, _ := net.SplitHostPort(at)
	proxy := "http://host.docker.internal:" + port
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy"} {
		out = append(out, "-e", k+"="+proxy)
	}
	// 100.96.0.1 is the gateway, which is this computer's loopback.
	return append(out, "-e", "NO_PROXY=127.0.0.1,localhost,::1", "-e", "no_proxy=127.0.0.1,localhost,::1",
		"--allow-cidr", "127.0.0.0/8", "--allow-cidr", "100.96.0.1/32", "--extra-ca-roots", ca)
}
