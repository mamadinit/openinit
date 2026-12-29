// Package mark holds the firewall marks that tie sockets, nftables and
// routing rules together.
package mark

const (
	Direct    = 0x4f10     // traffic that must bypass the VPN
	VPN       = 0x4f20     // traffic that must use the VPN
	OwnDirect = Direct | 1 // sockets opened by openinit itself (and openvpn's transport)
	OwnVPN    = VPN | 1
	Mask      = 0xfffffff0 // ignores the "own" nibble
)
