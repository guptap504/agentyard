package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// cmdCerts writes DIR/ca.pem + ca.key (the proxy's interception CA, name
// constrained to the swap hosts, like smolvm's machine CA) and
// DIR/upstream.pem + upstream.key (a self-signed cert the fake upstream
// serves for HOSTs).
func cmdCerts(args []string) error {
	if len(args) < 2 {
		return fmt.Errorf("certs DIR HOST...")
	}
	dir, hosts := args[0], args[1:]
	os.MkdirAll(dir, 0o700)
	caKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	caT := &x509.Certificate{
		SerialNumber:                big.NewInt(time.Now().UnixNano()),
		Subject:                     pkix.Name{CommonName: "agentyard P16 egress CA"},
		NotBefore:                   time.Now().Add(-time.Hour),
		NotAfter:                    time.Now().AddDate(1, 0, 0),
		IsCA:                        true,
		BasicConstraintsValid:       true,
		KeyUsage:                    x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		PermittedDNSDomains:         hosts,
		PermittedDNSDomainsCritical: true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caT, caT, &caKey.PublicKey, caKey)
	if err != nil {
		return err
	}
	writePair(filepath.Join(dir, "ca"), caDER, caKey)
	upKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	upT := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano() + 1),
		Subject:      pkix.Name{CommonName: hosts[0]},
		DNSNames:     hosts,
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().AddDate(1, 0, 0),
		IsCA:         true, BasicConstraintsValid: true, // self-signed, trusted directly by the proxy
		KeyUsage:    x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	upDER, err := x509.CreateCertificate(rand.Reader, upT, upT, &upKey.PublicKey, upKey)
	if err != nil {
		return err
	}
	writePair(filepath.Join(dir, "upstream"), upDER, upKey)
	fmt.Println("wrote", dir+"/{ca,upstream}.{pem,key}")
	return nil
}

func writePair(base string, der []byte, key *ecdsa.PrivateKey) {
	os.WriteFile(base+".pem", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644)
	kb, _ := x509.MarshalECPrivateKey(key)
	os.WriteFile(base+".key", pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}), 0o600)
}

// leafCache mints a leaf per host from the CA, once.
type leafCache struct {
	mu    sync.Mutex
	ca    *x509.Certificate
	key   *ecdsa.PrivateKey
	certs map[string]*tls.Certificate
}

func loadCA(dir string) (*leafCache, error) {
	pair, err := tls.LoadX509KeyPair(filepath.Join(dir, "ca.pem"), filepath.Join(dir, "ca.key"))
	if err != nil {
		return nil, err
	}
	ca, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return nil, err
	}
	return &leafCache{ca: ca, key: pair.PrivateKey.(*ecdsa.PrivateKey), certs: map[string]*tls.Certificate{}}, nil
}

func (c *leafCache) get(host string) (*tls.Certificate, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if t, ok := c.certs[host]; ok {
		return t, nil
	}
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: host},
		DNSNames:     []string{host},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().AddDate(0, 1, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, c.ca, &k.PublicKey, c.key)
	if err != nil {
		return nil, err
	}
	t := &tls.Certificate{Certificate: [][]byte{der, c.ca.Raw}, PrivateKey: k}
	c.certs[host] = t
	return t, nil
}
