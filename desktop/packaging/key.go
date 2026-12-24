package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"os"
	"strings"
)

// The release key is a base64 ed25519 seed, 32 bytes, as the Wails app's
// releases were signed with; mygo build takes the whole private key, 64
// bytes, which holds the seed and the public half. The two sign alike.
const (
	ourKey  = "AGENTYARD_SIGNING_KEY"
	mygoKey = "MYGO_UPDATER_PRIVATE_KEY"
)

// takeKey moves the release key out of this process's environment and
// returns it as mygo's variable, for the environment of mygo build alone, or
// "" without one. It prints nothing, and its error holds nothing of the key.
func takeKey() (env string, err error) {
	seed := os.Getenv(ourKey)
	os.Unsetenv(ourKey)
	os.Unsetenv(mygoKey)
	if strings.TrimSpace(seed) == "" {
		return "", nil
	}
	key, err := mygoPrivateKey(seed)
	if err != nil {
		return "", err
	}
	return mygoKey + "=" + key, nil
}

func mygoPrivateKey(seed string) (string, error) {
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(seed))
	if err != nil || len(b) != ed25519.SeedSize {
		return "", errors.New(ourKey + " isn't a base64 ed25519 seed")
	}
	return base64.StdEncoding.EncodeToString(ed25519.NewKeyFromSeed(b)), nil
}
