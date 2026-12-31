package launchers

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/nwverse/persona/server/internal/node/agentexec"
	"github.com/nwverse/persona/server/internal/node/agentexec/claude/claudemodels"
	"github.com/nwverse/persona/server/internal/node/agentexec/codex/codexmodels"
	"github.com/nwverse/persona/server/internal/node/machineops"
	"github.com/nwverse/persona/server/internal/node/machineops/launchers"
	"github.com/nwverse/persona/server/internal/nodeclient"
	"github.com/nwverse/persona/server/internal/osproc"
	"github.com/nwverse/persona/server/internal/proto"
)

// Inspect a probe before executing it against the resident launch socket.
// The CLI catalogs consume the same managed configuration as the node.
type modelProbe struct {
	agentexec.LauncherShell
	agentexec.LauncherFacts
	claudemodels.Host
	node      *fixture
	home, bin string
	config    launchers.Config
	managed   machineops.ManagedLaunchers
}

func newModelProbe(home, bin string) *modelProbe {
	p := &modelProbe{home: home, bin: bin}
	p.config = launchers.NewConfig(home, filepath.Dir(nodeclient.SocketPath()), bin, filepath.Join(home, ".claude"), &p.managed, new(atomic.Pointer[string]), nil, nil)
	return p
}
func openProbe(t *testing.T, home, bin string) (*modelProbe, error) {
	p := newModelProbe(home, bin)
	p.node = start(t, home)
	_, err := os.Stat(nodeclient.SocketPath())
	return p, err
}
func (p *modelProbe) configure(list []proto.ManagedLauncher) {
	p.managed.SetManaged(list)
	p.node.setManaged(list)
}
func (p *modelProbe) Managed(name string) (proto.ManagedLauncher, bool) {
	return p.managed.Launcher(name)
}
func (p *modelProbe) OwnConfig(name string) bool { _, managed := p.Managed(name); return !managed }
func (p *modelProbe) Run(_ context.Context, name string, _ bool) (agentexec.LauncherRun, bool) {
	m, ok := p.Managed(name)
	return launchers.ManagedRun(m), ok
}
func (p *modelProbe) Direct(name string) bool {
	return launchers.NewPrograms(nil, "").Direct(name, func() string { return "" })
}
func (p *modelProbe) Launcher(name string) string {
	return p.config.LauncherCommandQ(name, osproc.ShellQuote)
}
func (p *modelProbe) StartSettings(ctx context.Context, name, ours, dir string, profiles ...string) string {
	return p.config.ClaudeSettings(ctx, name, ours, dir, profiles...)
}
func (p *modelProbe) UserChoice() (model, effort string) {
	raw, _ := launchers.ReadSettings(filepath.Join(p.home, ".claude", "settings.json"), p.home, p.home)
	model, _ = raw["model"].(string)
	effort, _ = raw["effortLevel"].(string)
	return
}
func (p *modelProbe) localDefault(name string, models []proto.AgentModel) *proto.LocalCLIDefault {
	c := claudemodels.NewCatalog(p, p, p)
	return c.LocalDefault(context.Background(), agentexec.CatalogListed{Launcher: name, Models: proto.LauncherModels{Agent: "claude", Models: models}}).LocalDefault
}
func (p *modelProbe) modelsCommand(ctx context.Context, name, agent, dir string) (*exec.Cmd, error) {
	var c agentexec.CatalogCommand
	var err error
	if agent == "claude" {
		c, err = claudemodels.NewCatalog(p, p, p).Command(ctx, name, dir)
	} else {
		c, err = codexmodels.NewCatalog(p, p, nil).Command(ctx, name, dir)
	}
	if err != nil {
		return nil, err
	}
	return p.config.CatalogCommand(ctx, c, os.Getenv("SHELL"), "-ic"), nil
}
