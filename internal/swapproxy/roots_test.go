package swapproxy

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/pem"
	"os"
	"testing"
)

// The bundle an agent gets on every system: readable whole, with public
// roots and the proxy's own certificate. Without one (Windows had none) a
// harness that reads SSL_CERT_FILE refuses the proxy, and so reaches no model.
func TestBundleHasRootsAndCA(t *testing.T) {
	p, err := Start(t.Context(), Options{Dir: t.TempDir(), Hosts: []string{"api.example.test"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, none := range []bool{false, true} { // as here, and as on a system with no bundle file
		if none {
			defer func(was []string) { systemBundles = was }(systemBundles)
			systemBundles = nil
		}
		path, err := p.BundleFile()
		if err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(path)
		seen := map[[sha256.Size]byte]bool{}
		own := false
		for len(b) > 0 {
			var block *pem.Block
			if block, b = pem.Decode(b); block == nil {
				break
			}
			c, err := x509.ParseCertificate(block.Bytes)
			if err != nil {
				if none { // this system's own file may hold one
					t.Errorf("a certificate that doesn't parse: %v", err)
				}
				continue
			}
			sum := sha256.Sum256(c.Raw)
			if none && seen[sum] {
				t.Errorf("twice: %s", c.Subject)
			}
			seen[sum] = true
			own = own || c.Equal(p.ca.all[0].cert)
		}
		if len(seen) < 80 || !own {
			t.Errorf("no file here %v: %d certificates, the proxy's own %v", none, len(seen), own)
		}
	}
}
