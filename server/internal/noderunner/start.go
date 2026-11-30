package noderunner

import (
	"errors"
	"os/exec"

	"github.com/nwverse/persona/server/internal/noderunner/runnerproto"
	"github.com/nwverse/persona/server/internal/osproc"
)

var ErrDisabled = errors.New("node.runner_host is disabled")

// Start is the opt-in detached launch foundation. Production node spawning does
// not call it until the migration and adoption phases are implemented. The
// caller waits for validated metadata before treating the runner as ready and
// must reap the returned command (systemd-run can outlive its runner).
func Start(config runnerproto.Config, binary, dataDir, logDir, conv string, child []string) (*exec.Cmd, error) {
	if !config.RunnerHost {
		return nil, ErrDisabled
	}
	if _, _, err := paths(dataDir, conv); err != nil {
		return nil, err
	}
	if binary == "" || dataDir == "" || logDir == "" || len(child) == 0 {
		return nil, errors.New("incomplete runner launch")
	}
	args := []string{"runner", "--data-dir", dataDir, "--log-dir", logDir, "--conv", conv, "--"}
	args = append(args, child...)
	cmd := osproc.RunnerCommand(binary, args, conv)
	// nil streams are the null device, never the node's stderr or stdio pipes.
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return cmd, nil
}
