package nodecmd

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
)

// parseLoopbackListenAddr validates a local listener address for `net forward` and `net socks`. Only the loopback IP
// literals 127.0.0.1 and ::1, and the name localhost (bound as 127.0.0.1), are accepted; wildcard addresses (0.0.0.0,
// ::), LAN addresses and any other host name are refused.
func parseLoopbackListenAddr(raw string) (network, addr string, err error) {
	host, portStr, err := net.SplitHostPort(raw)
	if err != nil {
		return "", "", fmt.Errorf("invalid listen address %q (want 127.0.0.1:<port>, [::1]:<port> or localhost:<port>)", raw)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 0 || port > 65535 {
		return "", "", fmt.Errorf("invalid listen port %q (want 0-65535)", portStr)
	}
	if strings.EqualFold(host, "localhost") {
		return "tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), nil
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || ip.Zone() != "" {
		return "", "", fmt.Errorf("listen address %q must be 127.0.0.1, ::1 or localhost", raw)
	}
	switch ip {
	case netip.AddrFrom4([4]byte{127, 0, 0, 1}):
		return "tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), nil
	case netip.IPv6Loopback():
		return "tcp6", net.JoinHostPort("::1", strconv.Itoa(port)), nil
	default:
		return "", "", fmt.Errorf("listen address %q must be 127.0.0.1, ::1 or localhost", raw)
	}
}

// tcpConnAddrPorts extracts the client (remote) and listener (local) endpoints of an accepted TCP connection,
// unmapping IPv4-mapped IPv6 addresses so they match across IPv4 and dual-stack IPv6 tables.
func tcpConnAddrPorts(c net.Conn) (client, listen netip.AddrPort, err error) {
	ra, ok1 := c.RemoteAddr().(*net.TCPAddr)
	la, ok2 := c.LocalAddr().(*net.TCPAddr)
	if !ok1 || !ok2 {
		return netip.AddrPort{}, netip.AddrPort{}, errors.New("not a TCP connection")
	}
	client = ra.AddrPort()
	listen = la.AddrPort()
	if !client.IsValid() || !listen.IsValid() {
		return netip.AddrPort{}, netip.AddrPort{}, errors.New("invalid TCP endpoint address")
	}
	return netip.AddrPortFrom(client.Addr().Unmap(), client.Port()),
		netip.AddrPortFrom(listen.Addr().Unmap(), listen.Port()), nil
}

// checkProcNetSameUser verifies from Linux /proc/net/tcp and /proc/net/tcp6 contents that the connecting client's
// socket (local = client, remote = listen, state ESTABLISHED) exists and belongs to wantUID. It fails closed when no
// entry matches, when entries disagree, or when the uid differs.
func checkProcNetSameUser(tcp4Data, tcp6Data string, client, listen netip.AddrPort, wantUID int) error {
	if !client.IsValid() || !listen.IsValid() {
		return errors.New("invalid TCP endpoint address")
	}
	client = netip.AddrPortFrom(client.Addr().Unmap(), client.Port())
	listen = netip.AddrPortFrom(listen.Addr().Unmap(), listen.Port())

	found := false
	foundUID := -1
	for _, table := range []string{tcp4Data, tcp6Data} {
		uid, ok, conflict := findProcNetPeerUID(table, client, listen)
		if conflict {
			return errors.New("conflicting peer socket entries in /proc/net/tcp")
		}
		if !ok {
			continue
		}
		if found && uid != foundUID {
			return errors.New("conflicting peer socket entries in /proc/net/tcp")
		}
		found = true
		foundUID = uid
	}
	if !found {
		return errors.New("peer socket not found in /proc/net/tcp")
	}
	if foundUID != wantUID {
		return fmt.Errorf("peer socket belongs to uid %d, not %d", foundUID, wantUID)
	}
	return nil
}

// findProcNetPeerUID scans one /proc/net/tcp or /proc/net/tcp6 table for the client's ESTABLISHED (state 01) socket
// with local_address == client and rem_address == listen. conflict is true if matching rows disagree on uid.
func findProcNetPeerUID(data string, client, listen netip.AddrPort) (uid int, found, conflict bool) {
	for i, line := range strings.Split(data, "\n") {
		if i == 0 {
			continue
		}
		f := strings.Fields(line)
		// Columns: sl local_address rem_address st tx_queue:rx_queue tr:tm->when retrnsmt uid timeout inode ...
		if len(f) < 10 || f[3] != "01" {
			continue
		}
		local, ok := parseProcNetAddrPort(f[1])
		if !ok || local != client {
			continue
		}
		rem, ok := parseProcNetAddrPort(f[2])
		if !ok || rem != listen {
			continue
		}
		u, err := strconv.Atoi(f[7])
		if err != nil || u < 0 {
			return 0, false, true
		}
		if found && u != uid {
			return 0, false, true
		}
		found = true
		uid = u
	}
	return uid, found, false
}

// parseProcNetAddrPort decodes one hex address:port field from /proc/net/tcp or /proc/net/tcp6. Linux writes each
// 32-bit word in little-endian host order (0100007F:0438 is 127.0.0.1:1080).
func parseProcNetAddrPort(field string) (netip.AddrPort, bool) {
	hostHex, portHex, ok := strings.Cut(field, ":")
	if !ok {
		return netip.AddrPort{}, false
	}
	p, err := strconv.ParseUint(portHex, 16, 16)
	if err != nil {
		return netip.AddrPort{}, false
	}
	addr, ok := parseProcNetIP(hostHex)
	if !ok {
		return netip.AddrPort{}, false
	}
	return netip.AddrPortFrom(addr.Unmap(), uint16(p)), true
}

func parseProcNetIP(h string) (netip.Addr, bool) {
	switch len(h) {
	case 8:
		v, err := strconv.ParseUint(h, 16, 32)
		if err != nil {
			return netip.Addr{}, false
		}
		return netip.AddrFrom4([4]byte{byte(v), byte(v >> 8), byte(v >> 16), byte(v >> 24)}), true
	case 32:
		var b [16]byte
		for w := range 4 {
			v, err := strconv.ParseUint(h[w*8:w*8+8], 16, 32)
			if err != nil {
				return netip.Addr{}, false
			}
			b[w*4], b[w*4+1], b[w*4+2], b[w*4+3] = byte(v), byte(v>>8), byte(v>>16), byte(v>>24)
		}
		return netip.AddrFrom16(b), true
	default:
		return netip.Addr{}, false
	}
}

// lsofHasPeer reports whether `lsof -nP -a -u <uid> -iTCP -sTCP:ESTABLISHED -Fn` output lists the client's end of
// the connection (<client>-><listen>). Only that direction matches; the listener's own accepted socket (<listen>-><client>)
// never counts.
func lsofHasPeer(out string, client, listen netip.AddrPort) bool {
	if !client.IsValid() || !listen.IsValid() {
		return false
	}
	client = netip.AddrPortFrom(client.Addr().Unmap(), client.Port())
	listen = netip.AddrPortFrom(listen.Addr().Unmap(), listen.Port())
	for line := range strings.SplitSeq(out, "\n") {
		if len(line) < 2 || line[0] != 'n' {
			continue
		}
		leftStr, rightStr, ok := strings.Cut(strings.TrimSpace(line[1:]), "->")
		if !ok {
			continue
		}
		left, err1 := netip.ParseAddrPort(leftStr)
		right, err2 := netip.ParseAddrPort(rightStr)
		if err1 != nil || err2 != nil {
			continue
		}
		left = netip.AddrPortFrom(left.Addr().Unmap(), left.Port())
		right = netip.AddrPortFrom(right.Addr().Unmap(), right.Port())
		if left == client && right == listen {
			return true
		}
	}
	return false
}
