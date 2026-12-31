package node

import (
	"context"
	"encoding/json"

	"github.com/nwverse/persona/server/internal/node/machineops/launchers"
	localws "github.com/nwverse/persona/server/internal/node/taskworkspace/local"
	"github.com/nwverse/persona/server/internal/nodeproto"
	"github.com/nwverse/persona/server/internal/proto"
)

// spaceLaunchSettings adapts the node's settings-file and launcher discovery
// functions to the taskworkspace/local Space launch owner. The owner owns
// receipt validation and settings merge policy; these closures only supply raw
// JSON documents and launcher facts.
func spaceLaunchSettings(n *Node) localws.SpaceLaunchSettings {
	return localws.NewSpaceLaunchSettings(
		func(path string) ([]byte, error) {
			current, err := launchers.ReadSettingsFile(path)
			if err != nil {
				return nil, err
			}
			return json.Marshal(current)
		},
		func(dir, name string, data []byte) (string, error) {
			return launchers.WriteSettings(dir, name, data)
		},
		func(arg, cwd, home string) ([]byte, error) {
			current, err := launchers.ReadSettings(arg, cwd, home)
			if err != nil {
				return nil, err
			}
			return json.Marshal(current)
		},
		func(ctx context.Context, launcher string) string {
			return n.launcherConfig(ctx).LauncherOwnSettings(ctx, launcher)
		},
		func(launcher string) (proto.ManagedLauncher, bool) {
			return n.managed.Launcher(launcher)
		},
		func(launcher string, launcherInfo proto.ManagedLauncher, ours string) (string, error) {
			return n.launcherConfig().MergeManagedSettings(launcher, launcherInfo, ours)
		},
		func(name string) bool {
			return n.launcherConfig().LocalLauncher(name)
		},
		func(ctx context.Context, launcher string) (string, error) {
			probe, err := n.launcherConfig().Probe(ctx, launcher)
			if err != nil {
				return "", err
			}
			return launchers.SettingsArg(probe.Args), nil
		},
	)
}

func init() {
	nodeRPC(nodeproto.MethodWorkspaceSpacePrepare, func(n *Node, ctx context.Context, raw json.RawMessage) (any, error) {
		return n.localWorkspace().PrepareSpaceRPC(ctx, localWorkspaceHost{n: n}, raw)
	})
	nodeRPC(nodeproto.MethodWorkspaceScratchPrepare, func(n *Node, ctx context.Context, raw json.RawMessage) (any, error) {
		return n.localWorkspace().PrepareScratchRPC(ctx, localWorkspaceHost{n: n}, raw)
	})
	nodeRequest("workspace.resolve", func(n *Node, _ context.Context, raw json.RawMessage) (any, error) {
		return n.localWorkspace().ResolveWorkspaceRPC(localWorkspaceHost{n: n}, raw)
	})
	nodeRequest("workspace.create", func(n *Node, ctx context.Context, raw json.RawMessage) (any, error) {
		return n.localWorkspace().CreateWorkspaceProjectRPC(ctx, localWorkspaceHost{n: n}, raw)
	})
}
