package launchers

import (
	"context"
	"time"

	"github.com/nwverse/persona/server/internal/node/agentexec/agy/panebind"
	"github.com/nwverse/persona/server/internal/node/agyswarm"
	"github.com/nwverse/persona/server/internal/node/machineops"
	"github.com/nwverse/persona/server/internal/proto"
)

// Prefetch fetches pushed entries in catalog order, with one active pull.
func (n Config) Prefetch(prefetch []string, conn machineops.PullConn) {
	if len(prefetch) > 0 {
		go func() {
			for _, name := range prefetch {
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				if err := n.managed.Ensure(ctx, name, conn); err != nil {
					n.logf("launcher %s: not kept on this computer: %v", name, err)
				}
				cancel()
			}
		}()
	}
}

// ForLaunch resolves the entry and prepares the local socket reply from the
// same revision. The desktop catalog, if any, is supplied by the caller.
func (n Config) ForLaunch(name string, conn machineops.PullConn) (proto.ManagedLauncher, map[string]any) {
	l, ok := n.managed.Launcher(name)
	if !ok {
		return proto.ManagedLauncher{}, map[string]any{"error": "no launcher " + name + " in Persona (设置 › 模型), or the hub has not sent it yet"}
	}
	if l.Withheld {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		var err error
		l, err = n.managed.Ready(ctx, name, conn)
		cancel()
		if err != nil {
			return proto.ManagedLauncher{}, map[string]any{"error": err.Error()}
		}
	}
	out := n.Environment(l, name)

	return l, out
}

// UserDefined: the list has a launcher of agent's that the user defined (a function, an alias or a wrapper script),
// not the plain CLI and not a runtime's.
func UserDefined(list []proto.Launcher, agent string) bool {
	for _, l := range list {
		if l.Source != "" && l.Source != "zshrc" && l.Source != "path" {
			continue
		}
		a := l.Agent
		if a == "" {
			a = "claude"
		}
		if a == agent && l.Name != agent {
			return true
		}
	}
	return false
}

// AgyChannel pulls a managed channel only when the session is about to use it.
func (n Config) AgyChannel(ctx context.Context, launcher string, conn machineops.PullConn) (*panebind.ChannelSpec, error) {
	cat, ok := n.managed.Catalog(launcher)
	if !ok || cat.AgentType() != "agy" {
		return nil, nil
	}
	if err := n.managed.Ensure(ctx, launcher, conn); err != nil {
		return nil, err
	}
	l, ok := n.managed.Launcher(launcher)
	if !ok || l.AgentType() != "agy" {
		return nil, nil
	}
	rawEnv := ManagedEnv(l)
	if len(rawEnv) == 0 && l.APIKey == "" {
		return nil, nil
	}
	return panebind.NewChannelSpecFromEnvList(l.Name, l.Rev, rawEnv), nil
}

// AgyCatalogDirs uses the public catalog even after a private entry has been pulled.
func (n Config) AgyCatalogDirs() []string {
	var raw []string
	for _, l := range n.managed.CatalogEntries() {
		if l.AgentType() == "agy" {
			raw = append(raw, agyswarm.DataDirFromEnvSlice(ManagedEnv(l)))
		}
	}
	return raw
}
