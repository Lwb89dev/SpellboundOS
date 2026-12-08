//go:build linux && !devnet

package main

const buildNetworkProfile = "production-offline"

func buildAllowsDirectNetwork() bool {
	return false
}
