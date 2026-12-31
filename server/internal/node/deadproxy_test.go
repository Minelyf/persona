package node

import (
	"net"
	"testing"

	"github.com/nwverse/persona/server/internal/node/netdiag"
)

// proxyPorts: an address something listens on and one nothing does (a proxy app that has quit). The answers the
// checks remember are forgotten after the test.
func proxyPorts(t *testing.T) (alive, dead string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	forgetProxyChecks(t)
	return "http://" + ln.Addr().String(), "http://127.0.0.1:1"
}

func forgetProxyChecks(t *testing.T) {
	t.Helper()
	reset := netdiag.ResetProxyChecks
	reset()
	t.Cleanup(reset)
}
