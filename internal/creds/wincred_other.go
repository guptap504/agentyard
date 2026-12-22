//go:build !windows

package creds

import "errors"

// osCredential is Windows' alone.
func osCredential(string) ([]byte, error) {
	return nil, errors.New("the Credential Manager is Windows'")
}
