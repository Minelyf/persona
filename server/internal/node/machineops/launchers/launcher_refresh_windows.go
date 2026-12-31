package launchers

import (
	"github.com/nwverse/persona/server/internal/node/agentexec/termhost/hostproc"
)

func ProcessEnv(pid int) map[string]string {
	p, err := hostproc.ReadWinProc(uint32(pid), []string{ManagedLaunchConfigEnv})
	if err != nil {
		return nil
	}
	return p.Env()
}
