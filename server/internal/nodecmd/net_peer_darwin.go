//go:build darwin

package nodecmd

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strconv"
	"time"
)

const sameUserCheckSupported = true

// checkSameUserPeer verifies on macOS that the connecting socket of c belongs to the current OS user via lsof.
// Running as a normal user, lsof sees only the user's own processes, and -a -u <uid> restricts it to the caller's uid.
func checkSameUserPeer(ctx context.Context, c net.Conn) error {
	client, listen, err := tcpConnAddrPorts(c)
	if err != nil {
		return err
	}
	lctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(lctx, "lsof", "-nP", "-a", "-u", strconv.Itoa(os.Getuid()), "-iTCP", "-sTCP:ESTABLISHED", "-Fn").Output()
	if err != nil {
		return fmt.Errorf("lsof same-user check: %w", err)
	}
	if !lsofHasPeer(string(out), client, listen) {
		return errors.New("peer socket is not owned by the current user")
	}
	return nil
}
