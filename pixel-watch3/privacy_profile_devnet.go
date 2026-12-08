//go:build linux && devnet

package main

import "os"

const buildNetworkProfile = "devnet"

func buildAllowsDirectNetwork() bool {
	return os.Getenv("SPELLBOUND_DEVNET") == "1"
}
