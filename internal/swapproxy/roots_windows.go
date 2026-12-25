package swapproxy

import (
	"bytes"
	"slices"
	"unsafe"

	"golang.org/x/sys/windows"
)

// storeRoots is the roots this account trusts for servers (its own, the
// machine's and policy's: the ROOT store shows them all), and what it
// distrusts.
func storeRoots() (trusted, distrusted [][]byte) {
	for der, ctx := range certsIn("ROOT") {
		if forServers(ctx) {
			trusted = append(trusted, der)
		}
	}
	for der := range certsIn("Disallowed") {
		distrusted = append(distrusted, der)
	}
	return trusted, distrusted
}

// certsIn is each certificate of a system store, a copy of its DER; the
// context is good until the next.
func certsIn(store string) func(yield func([]byte, *windows.CertContext) bool) {
	return func(yield func([]byte, *windows.CertContext) bool) {
		name, err := windows.UTF16PtrFromString(store)
		if err != nil {
			return
		}
		h, err := windows.CertOpenSystemStore(0, name)
		if err != nil {
			return
		}
		defer windows.CertCloseStore(h, 0)
		var c *windows.CertContext
		for {
			// It frees the one before.
			if c, err = windows.CertEnumCertificatesInStore(h, c); err != nil || c == nil {
				return
			}
			if c.EncodingType&windows.X509_ASN_ENCODING == 0 {
				continue
			}
			if !yield(bytes.Clone(unsafe.Slice(c.EncodedCert, c.Length)), c) {
				windows.CertFreeCertificateContext(c)
				return
			}
		}
	}
}

var procGetEKU = windows.NewLazySystemDLL("crypt32.dll").NewProc("CertGetEnhancedKeyUsage")

const (
	oidServerAuth = "1.3.6.1.5.5.7.3.1"
	oidAnyUsage   = "2.5.29.37.0"
)

// forServers says whether a root vouches for servers: Windows also trusts
// some for signing code alone, which it notes beside the certificate.
func forServers(c *windows.CertContext) bool {
	var n uint32
	if r, _, _ := procGetEKU.Call(uintptr(unsafe.Pointer(c)), 0, 0, uintptr(unsafe.Pointer(&n))); r == 0 || n < uint32(unsafe.Sizeof(windows.CertEnhKeyUsage{})) {
		return false
	}
	buf := make([]uintptr, (uintptr(n)+unsafe.Sizeof(uintptr(0))-1)/unsafe.Sizeof(uintptr(0)))
	r, _, e := procGetEKU.Call(uintptr(unsafe.Pointer(c)), 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n)))
	if r == 0 {
		return false
	}
	u := (*windows.CertEnhKeyUsage)(unsafe.Pointer(&buf[0]))
	if u.Length == 0 {
		return e == windows.Errno(windows.CRYPT_E_NOT_FOUND) // no limit; else none at all
	}
	return slices.ContainsFunc(unsafe.Slice(u.UsageIdentifiers, u.Length), func(id *byte) bool {
		s := windows.BytePtrToString(id)
		return s == oidServerAuth || s == oidAnyUsage
	})
}
