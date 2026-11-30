//go:build linux

package nodecmd

import (
	"context"
	"fmt"
	"net"
	"os"
)

const sameUserCheckSupported = true

// checkSameUserPeer verifies on Linux that the connecting socket of c belongs to the current OS user by reading
// /proc/net/tcp and /proc/net/tcp6.
func checkSameUserPeer(_ context.Context, c net.Conn) error {
	client, listen, err := tcpConnAddrPorts(c)
	if err != nil {
		return err
	}
	tcp4, err4 := os.ReadFile("/proc/net/tcp")
	tcp6, err6 := os.ReadFile("/proc/net/tcp6")
	if err4 != nil && err6 != nil {
		return fmt.Errorf("read /proc/net/tcp: %w", err4)
	}
	return checkProcNetSameUser(string(tcp4), string(tcp6), client, listen, os.Getuid())
}
