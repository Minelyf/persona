//go:build !linux && !darwin

package nodecmd

import (
	"context"
	"fmt"
	"net"
	"runtime"
)

const sameUserCheckSupported = false

func checkSameUserPeer(_ context.Context, _ net.Conn) error {
	return fmt.Errorf("same-user check is not supported on %s", runtime.GOOS)
}
