package node

import (
	"context"
	"github.com/nwverse/persona/server/internal/node/machineops/doctor"
	"io"
	"os"

	"github.com/nwverse/persona/server/internal/identity"
	"github.com/nwverse/persona/server/internal/node/agentexec/cursor"
	"github.com/nwverse/persona/server/internal/nodeclient"
)

func CursorHooksCommand(args []string, out io.Writer) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	dir := identity.DataDir(home)
	_, bin, err := selfProgram(home, dir)
	if err != nil {
		return err
	}
	bin = doctor.ResolveNodeProgram(context.Background(), nodeclient.SocketPath(), home, dir, bin)
	return cursor.RunHooksCommand(cursor.HooksFile(home), bin, dir, home, args, out)
}
