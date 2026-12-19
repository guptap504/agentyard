package smolvm

import "errors"

// packIdentity: smolvm doesn't run on Windows.
func packIdentity(string) (string, error) { return "", errors.New("smolvm doesn't run on Windows") }
