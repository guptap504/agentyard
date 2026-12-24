//go:build !windows

package swapproxy

func storeRoots() (trusted, distrusted [][]byte) { return nil, nil }
