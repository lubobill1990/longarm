//go:build android

package platform

import (
	"context"
	"net"
	"os"
	"time"
)

// Android has no /etc/resolv.conf (its resolver is netd, reached through
// bionic's libc, which a binary without cgo can't call), so Go's own
// resolver falls back to [::1]:53 and every lookup fails. Without the file
// lookups go to public DNS servers instead; Termux's resolv.conf (in its
// prefix, not /etc) lists the same kind of servers.
func init() {
	if _, err := os.Stat("/etc/resolv.conf"); err == nil {
		return
	}
	servers := []string{"223.5.5.5:53", "8.8.8.8:53", "1.1.1.1:53"}
	net.DefaultResolver = &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			d := net.Dialer{Timeout: 3 * time.Second}
			var err error
			for _, s := range servers {
				var c net.Conn
				if c, err = d.DialContext(ctx, network, s); err == nil {
					return c, nil
				}
			}
			return nil, err
		},
	}
}
