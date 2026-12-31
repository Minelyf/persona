//go:build !darwin && !windows

package launchers

import (
	"runtime"

	"github.com/nwverse/persona/server/internal/node/agentexec/termhost/hostproc"
)

func ProcessEnv(pid int) map[string]string {
	if runtime.GOOS != "linux" {
		return nil
	}
	if pid <= 0 {
		return nil
	}
	raw, err := hostproc.ReadProcEnviron(pid)
	if err != nil {
		return nil
	}
	return ParseProcessEnviron([]byte(raw))
}
