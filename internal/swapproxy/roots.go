package swapproxy

import (
	"bytes"
	"crypto/sha256"
	"crypto/x509"
	"encoding/pem"
	"time"

	"golang.org/x/crypto/x509roots/fallback/bundle"
)

// rootsPEM is the roots of a system that keeps them in no file: the ones in
// its certificate store (a company's own too), and Mozilla's, since Windows
// fetches a public root only once something asks it about a site. What the
// store distrusts is left out, as are Mozilla's roots that are trusted only
// under conditions a PEM file can't say.
func rootsPEM() []byte {
	trusted, distrusted := storeRoots()
	for r := range bundle.Roots() {
		if r.Constraint == nil {
			trusted = append(trusted, r.Certificate)
		}
	}
	skip := map[[sha256.Size]byte]bool{}
	for _, der := range distrusted {
		skip[sha256.Sum256(der)] = true
	}
	var out bytes.Buffer
	for _, der := range trusted {
		sum := sha256.Sum256(der)
		if skip[sum] {
			continue
		}
		skip[sum] = true
		// One that doesn't parse would have some readers refuse the file.
		if c, err := x509.ParseCertificate(der); err != nil || time.Now().After(c.NotAfter) {
			continue
		}
		_ = pem.Encode(&out, &pem.Block{Type: "CERTIFICATE", Bytes: der})
	}
	return out.Bytes()
}
