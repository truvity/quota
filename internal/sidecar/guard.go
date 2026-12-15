package sidecar

import (
	"os"

	"github.com/truvity/atoom/socket"
)

// withOwnUID returns allow, and with a list of uids that does not admit the sidecar's own uid, one that does. atoom's socket.AllowUIDs
// admits exactly the uids listed and does not imply the uid of the process, so a manifest that lists only the product's uid would refuse
// the sidecar's own probe (decision 0008). The default (the process's own uid) and --allow-any-uid already admit it and are returned
// as they are. This is the one place where the sidecar's guard is not exactly atoom's.
func withOwnUID(allow socket.Allow, own uint32) socket.Allow {
	if allow.Admits(own, own) {
		return allow
	}
	return socket.AllowFunc(func(p socket.Peer, _ string) string {
		if p.UID == own || allow.Admits(p.UID, own) {
			return ""
		}
		return socket.ReasonCaller
	})
}

// ownUID is the effective uid of the process.
func ownUID() uint32 { return uint32(os.Geteuid()) } //nolint:gosec // a uid is non-negative
