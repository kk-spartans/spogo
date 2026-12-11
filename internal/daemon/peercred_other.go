//go:build !linux

package daemon

import "net"

// peerAllowed is a no-op on platforms without SO_PEERCRED support.
func peerAllowed(net.Conn) bool {
	return true
}
