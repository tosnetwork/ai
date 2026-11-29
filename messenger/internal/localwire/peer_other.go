//go:build !linux

package localwire

import (
	"errors"
	"net"
)

// PeerCheckAvailable reports whether this platform identifies Unix peers.
const PeerCheckAvailable = false

// VerifyPeer relies on the private socket directory where peer credentials
// are unavailable.
func VerifyPeer(net.Conn) error { return nil }

// PeerUID is unavailable without peer credentials.
func PeerUID(net.Conn) (uint32, error) {
	return 0, errors.New("peer credentials are unavailable on this platform")
}
