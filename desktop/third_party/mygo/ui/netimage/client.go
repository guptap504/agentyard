package netimage

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/egoist/mygo/netproxy"
)

var (
	prefixThisNet        = netip.MustParsePrefix("0.0.0.0/8")
	prefixCGNAT          = netip.MustParsePrefix("100.64.0.0/10")
	prefixReservedV4     = netip.MustParsePrefix("240.0.0.0/4")
	prefixIPv4Compat     = netip.MustParsePrefix("::/96")
	prefixIPv4Translated = netip.MustParsePrefix("::ffff:0:0:0/96")
	prefixNAT64WellKnown = netip.MustParsePrefix("64:ff9b::/96")
	prefixNAT64Local     = netip.MustParsePrefix("64:ff9b:1::/48")
	prefixDiscardV6      = netip.MustParsePrefix("100::/64")
)

var defaultHTTP struct {
	once   sync.Once
	client *http.Client
}

func defaultClient() *http.Client {
	defaultHTTP.once.Do(func() {
		defaultHTTP.client = newDefaultClient(netproxy.Proxy)
	})
	return defaultHTTP.client
}

type proxyURLKey struct{}

// safeTransport routes proxied requests through via (so local or private
// proxies configured by the user work) and direct requests through direct
// (whose dialer validates the resolved IP right before connect, preventing
// SSRF and DNS rebinding). Every request is validated by validateURL first.
// In browsers (GOOS=js), direct leaves DialContext unset so Go's net/http uses
// the browser's Fetch API instead of attempting to dial a socket; validateURL
// still checks the initial URL and checkBrowserRedirect checks the final URL
// when Fetch followed a redirect.
type safeTransport struct {
	proxy  func(*http.Request) (*url.URL, error)
	direct *http.Transport
	via    *http.Transport
}

func newDefaultClient(proxy func(*http.Request) (*url.URL, error)) *http.Client {
	if proxy == nil {
		proxy = netproxy.Proxy
	}
	direct := http.DefaultTransport.(*http.Transport).Clone()
	direct.Proxy = nil
	if runtime.GOOS != "js" {
		dialer := &net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
			Control:   checkPublicAddr,
		}
		direct.DialContext = dialer.DialContext
	}

	via := http.DefaultTransport.(*http.Transport).Clone()
	via.Proxy = func(req *http.Request) (*url.URL, error) {
		u, _ := req.Context().Value(proxyURLKey{}).(*url.URL)
		if u == nil {
			return nil, errors.New("netimage: missing proxy URL")
		}
		return u, nil
	}

	return &http.Client{
		Transport:     &safeTransport{proxy: proxy, direct: direct, via: via},
		CheckRedirect: checkRedirect,
	}
}

func (t *safeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := validateURL(req.URL); err != nil {
		return nil, err
	}
	proxyURL, err := t.proxy(req)
	if err != nil {
		return nil, err
	}
	var res *http.Response
	if proxyURL != nil {
		r := req.Clone(context.WithValue(req.Context(), proxyURLKey{}, proxyURL))
		res, err = t.via.RoundTrip(r)
	} else {
		res, err = t.direct.RoundTrip(req)
	}
	if err != nil {
		return nil, err
	}
	if runtime.GOOS == "js" {
		if err := checkBrowserRedirect(req, res); err != nil {
			return nil, err
		}
	}
	return res, nil
}

// checkBrowserRedirect validates the final URL reported by Go's Fetch-backed
// RoundTripper when the browser followed a redirect transparently (bypassing
// http.Client.CheckRedirect).
func checkBrowserRedirect(orig *http.Request, res *http.Response) error {
	if res.Request == nil || res.Request.URL == nil || res.Request.URL == orig.URL {
		return nil
	}
	if err := checkRedirect(res.Request, []*http.Request{orig}); err != nil {
		if res.Body != nil {
			res.Body.Close()
		}
		return err
	}
	return nil
}

func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("netimage: stopped after 10 redirects")
	}
	if err := validateURL(req.URL); err != nil {
		return err
	}
	if len(via) > 0 && strings.EqualFold(via[len(via)-1].URL.Scheme, "https") && strings.EqualFold(req.URL.Scheme, "http") {
		return fmt.Errorf("netimage: refusing https-to-http redirect to %s", req.URL.Redacted())
	}
	return nil
}

func validateURL(u *url.URL) error {
	if u == nil {
		return errors.New("netimage: empty URL")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("netimage: unsupported URL scheme %q", u.Scheme)
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" {
		return errors.New("netimage: missing URL host")
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return fmt.Errorf("netimage: refusing request to %s", u.Redacted())
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if !isPublicIP(ip) {
			return fmt.Errorf("netimage: refusing request to non-public address %s", u.Redacted())
		}
		return nil
	}
	if isNumericHost(host) {
		return fmt.Errorf("netimage: refusing request to non-canonical address %s", u.Redacted())
	}
	return nil
}

// isNumericHost reports whether every dot-separated label of host parses as a
// decimal, octal, or hexadecimal integer (such as 2130706433, 0x7f000001,
// 0177.0.0.1, or 127.1), which resolvers and proxies may treat as IPv4
// addresses even though netip.ParseAddr rejects them.
func isNumericHost(host string) bool {
	if host == "" {
		return false
	}
	for label := range strings.SplitSeq(host, ".") {
		if label == "" {
			return false
		}
		if _, err := strconv.ParseUint(label, 0, 64); err != nil {
			return false
		}
	}
	return true
}

func checkPublicAddr(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("netimage: refusing connection to %q: %w", address, err)
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || !isPublicIP(ip) {
		return fmt.Errorf("netimage: refusing connection to non-public address %s", host)
	}
	return nil
}

func isPublicIP(ip netip.Addr) bool {
	if !ip.IsValid() {
		return false
	}
	ip = ip.WithZone("").Unmap()
	if ip.Is6() {
		if prefixNAT64WellKnown.Contains(ip) || prefixIPv4Translated.Contains(ip) {
			a := ip.As16()
			return isPublicIP(netip.AddrFrom4([4]byte(a[12:16])))
		}
		if prefixNAT64Local.Contains(ip) || prefixIPv4Compat.Contains(ip) || prefixDiscardV6.Contains(ip) {
			return false
		}
	} else {
		if prefixThisNet.Contains(ip) || prefixCGNAT.Contains(ip) || prefixReservedV4.Contains(ip) {
			return false
		}
	}
	return ip.IsGlobalUnicast() && !ip.IsPrivate()
}
