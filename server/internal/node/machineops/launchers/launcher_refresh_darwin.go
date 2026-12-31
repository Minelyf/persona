package launchers

import (
	"github.com/nwverse/persona/server/internal/node/agentexec/termhost"
	"golang.org/x/sys/unix"
)

func ProcessEnv(pid int) map[string]string {
	const kernProcArgs2 = 49
	raw, err := unix.SysctlRaw("kern", kernProcArgs2, pid)
	if err != nil {
		return nil
	}
	env, ok := termhost.OrcaDarwinProcessEnv(raw)
	if !ok {
		return nil
	}
	return ParseProcessEnviron(env)
}
