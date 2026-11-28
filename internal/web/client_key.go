package web

import (
	"net/netip"

	"github.com/gin-gonic/gin"
)

// clientKey is the part of a per-IP limiter key that names the client: the
// IPv4 address, or the /64 prefix of an IPv6 one, because a single home
// connection owns a whole /64 and can take a new address for every request.
// Anything that does not parse is used as it is, and no address at all gets a
// fixed name, so the key is never empty. It reads c.ClientIP() only, which
// honours the trusted-proxy wiring of Router.
func clientKey(c *gin.Context) string {
	raw := c.ClientIP()
	addr, err := netip.ParseAddr(raw)
	if err != nil {
		if raw == "" {
			return "unknown"
		}
		return raw
	}
	addr = addr.Unmap()
	if addr.Is4() {
		return addr.String()
	}
	prefix, err := addr.Prefix(64)
	if err != nil {
		return raw
	}
	return prefix.String()
}
