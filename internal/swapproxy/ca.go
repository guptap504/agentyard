package swapproxy

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/sys"
)

// The interception CA is name-constrained to the hosts the proxy may
// swap on, so even its key can't mint a certificate for any other site.
// Only processes the daemon starts trust it (NODE_EXTRA_CA_CERTS,
// SSL_CERT_FILE): never the system store.
type ca struct {
	mu    sync.Mutex
	cert  *x509.Certificate
	key   *ecdsa.PrivateKey
	hosts []string
	leafs map[string]*tls.Certificate
}

// cas are the proxy's: one, and another for the hosts that agents got to need
// since it was made. Agents that run trust those there were at their start, and
// go on with them; what starts later trusts all.
type cas struct {
	dir string
	mu  sync.Mutex
	all []*ca
}

// loadCA reads dir/ca.pem, which has every certificate, and their keys (ca.key,
// and ca-2.key for the second), or makes the first when it's missing or expires
// within a month. What they don't cover of hosts gets another one.
func loadCA(dir string, hosts []string) (*cas, error) {
	c := &cas{dir: dir}
	if all, err := readCAs(dir); err == nil && !slices.ContainsFunc(all, func(c *ca) bool { return time.Until(c.cert.NotAfter) <= 30*24*time.Hour }) {
		c.all = all
	}
	return c, c.cover(hosts)
}

// cover has every one of hosts be in one of them.
func (c *cas) cover(hosts []string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	var more []string
	for _, h := range hosts {
		if c.of(h) == nil && !slices.Contains(more, h) {
			more = append(more, h)
		}
	}
	if len(more) == 0 && len(c.all) > 0 {
		return nil
	}
	slices.Sort(more)
	one, err := makeCA(more)
	if err != nil {
		return err
	}
	kb, err := x509.MarshalECPrivateKey(one.key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		return err
	}
	// The key first: a certificate without one isn't read.
	if err := sys.WriteAtomic(keyFile(c.dir, len(c.all)), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}), 0o600); err != nil {
		return err
	}
	all := append(slices.Clone(c.all), one)
	if err := sys.WriteAtomic(filepath.Join(c.dir, "ca.pem"), pemOf(all), 0o644); err != nil {
		return err
	}
	c.all = all
	return nil
}

func keyFile(dir string, i int) string {
	if i == 0 {
		return filepath.Join(dir, "ca.key")
	}
	return filepath.Join(dir, fmt.Sprintf("ca-%d.key", i+1))
}

// of is the one for host (nil: none). Callers hold mu.
func (c *cas) of(host string) *ca {
	for _, one := range c.all {
		if slices.Contains(one.hosts, host) {
			return one
		}
	}
	return nil
}

func (c *cas) covers(host string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.of(host) != nil
}

// leaf is the certificate the proxy shows for host.
func (c *cas) leaf(host string) (*tls.Certificate, error) {
	c.mu.Lock()
	one := c.of(host)
	c.mu.Unlock()
	if one == nil {
		return nil, fmt.Errorf("swap proxy: %s isn't a host it opens", host)
	}
	return one.leaf(host)
}

// pem is the certificates, for a trust bundle.
func (c *cas) pem() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return pemOf(c.all)
}

func pemOf(all []*ca) []byte {
	var out []byte
	for _, one := range all {
		out = append(out, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: one.cert.Raw})...)
	}
	return out
}

func makeCA(hosts []string) (*ca, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	// A key and a name of its own: a program that finds its issuer by name
	// mustn't take one for the other.
	name := "agentyard credential swap (this account only)"
	pub, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return nil, err
	}
	id := sha256.Sum256(pub)
	tmpl := &x509.Certificate{
		SerialNumber:                serial,
		Subject:                     pkix.Name{CommonName: name, SerialNumber: hex.EncodeToString(id[:6])},
		SubjectKeyId:                id[:20],
		NotBefore:                   time.Now().Add(-time.Hour),
		NotAfter:                    time.Now().AddDate(2, 0, 0),
		IsCA:                        true,
		BasicConstraintsValid:       true,
		MaxPathLenZero:              true,
		KeyUsage:                    x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		PermittedDNSDomains:         hosts,
		PermittedDNSDomainsCritical: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	return &ca{cert: cert, key: key, hosts: hosts, leafs: map[string]*tls.Certificate{}}, nil
}

func readCAs(dir string) ([]*ca, error) {
	rest, err := os.ReadFile(filepath.Join(dir, "ca.pem"))
	if err != nil {
		return nil, err
	}
	var out []*ca
	for {
		var b *pem.Block
		if b, rest = pem.Decode(rest); b == nil {
			break
		}
		kb, err := os.ReadFile(keyFile(dir, len(out)))
		if err != nil {
			return nil, err
		}
		pair, err := tls.X509KeyPair(pem.EncodeToMemory(b), kb)
		if err != nil {
			return nil, err
		}
		cert, err := x509.ParseCertificate(pair.Certificate[0])
		if err != nil {
			return nil, err
		}
		key, ok := pair.PrivateKey.(*ecdsa.PrivateKey)
		if !ok {
			return nil, errors.New("ca.key isn't an EC key")
		}
		out = append(out, &ca{cert: cert, key: key, hosts: cert.PermittedDNSDomains, leafs: map[string]*tls.Certificate{}})
	}
	if len(out) == 0 {
		return nil, errors.New("ca.pem has no certificate")
	}
	return out, nil
}

// leaf mints (once) the certificate the proxy shows for host.
func (c *ca) leaf(host string) (*tls.Certificate, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if t, ok := c.leafs[host]; ok && time.Until(t.Leaf.NotAfter) > time.Hour {
		return t, nil
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: host},
		DNSNames:     []string{host},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().AddDate(0, 1, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, c.cert, &key.PublicKey, c.key)
	if err != nil {
		return nil, err
	}
	leaf, _ := x509.ParseCertificate(der)
	t := &tls.Certificate{Certificate: [][]byte{der, c.cert.Raw}, PrivateKey: key, Leaf: leaf}
	c.leafs[host] = t
	return t, nil
}
