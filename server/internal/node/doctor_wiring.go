package node

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"runtime"

	"github.com/nwverse/persona/server/internal/claudeplugin"
	"github.com/nwverse/persona/server/internal/herdr"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/identity"
	"github.com/nwverse/persona/server/internal/node/localext/program"
	"github.com/nwverse/persona/server/internal/node/machineops/doctor"
	"github.com/nwverse/persona/server/internal/nodeclient"
	"github.com/nwverse/persona/server/internal/proto"
)

// DefaultDoctorOptions is this machine's: the same places the node itself uses,
// without creating or moving any. The pure diagnostic core is
// machineops/doctor; this root builder binds the node-owned generators, probes
// and LaunchAgent machinery through narrow ports.
func DefaultDoctorOptions() (doctor.Options, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return doctor.Options{}, err
	}
	dir := identity.DataDir(home)
	// The node's own spelling of this program (selfprogram.go): the generated files name it, and another one would
	// read as stale here and --fix would write them back the other way. On split-binary installs where persona-node
	// serves the node while the user invokes `personad node doctor`, resolve the active node program so doctor checks
	// and fixes against persona-node rather than fighting it.
	_, bin, err := selfProgram(home, dir)
	if err != nil {
		return doctor.Options{}, err
	}
	nodeSock := nodeclient.SocketPath()
	bin = doctor.ResolveNodeProgram(context.Background(), nodeSock, home, dir, bin)
	opts := doctor.Options{
		Dir: dir, Bin: bin,
		NodeSock: nodeSock, RuntimeSock: RuntimeSocketPath(), HerdrSock: herdr.SocketPath(),
		ClaudeConfigDir: nodeclient.ClaudeDir(home), ClaudeVersion: claudeVersion, ClaudeProbe: claudeProbe,
		Orca:          func(ctx context.Context) proto.Engine { return orcaEngine(ctx, orcaClient()) },
		SessionRoutes: sessionRoutesCheckFromNode(nodeSock),
		CodexHooks:    codexHooksCheckFromNode(nodeSock, home),
		CodexHooksFix: codexHooksFixFor(home, dir, bin),
		ClaudePlugin:  doctorClaudePlugin,
	}
	if an := (&Node{home: home, dir: dir, bin: bin}); an.agyInstalled() {
		opts.AgyHooksFile = an.agyHooksFile()
	}
	doctor.UseLaunchd(&opts, home)
	// Under the node's agent (a claude the node started runs the doctor) a reload would stop the doctor too: under
	// either label, today's or the one a Mac set up before the rename keeps.
	opts.InsideNode = doctor.IsNodeLaunchdLabel(os.Getenv("XPC_SERVICE_NAME"))
	if runtime.GOOS != "windows" {
		opts.Preflight = preflightFromNode(opts.NodeSock, home, opts.ClaudeConfigDir)
	}
	if runtime.GOOS == "linux" {
		opts.MemoryProtection = doctor.CheckMemoryProtection
	}
	ensureDoctorPorts(&opts)
	return opts, nil
}

// ensureDoctorPorts fills any ports a caller or test left nil so a bare
// doctor.Options runs against the node's real generator, sandbox and launchd wiring.
func ensureDoctorPorts(opts *doctor.Options) {
	if opts.GenerateFiles == nil {
		opts.GenerateFiles = func(bin, dir string) ([]doctor.GeneratedFile, error) {
			files, err := generatedFiles(bin, dir)
			out := make([]doctor.GeneratedFile, len(files))
			for i, f := range files {
				out[i] = doctor.GeneratedFile{Group: f.Group, Rel: f.Rel, Content: f.Content}
			}
			return out, err
		}
	}
	if opts.WriteFiles == nil {
		opts.WriteFiles = func(dir string, files []doctor.GeneratedFile) error {
			root := make([]generatedFile, len(files))
			for i, f := range files {
				root[i] = generatedFile{Group: f.Group, Rel: f.Rel, Content: f.Content}
			}
			return writeGeneratedFiles(dir, root)
		}
	}
	if opts.ExtensionOwner == nil {
		opts.ExtensionOwner = func(dataDir, programPath string) string {
			return doctor.ExtensionHookOwner(dataDir, programPath, program.Owns)
		}
	}
	if opts.SandboxOn == nil {
		opts.SandboxOn = agentSandboxOn
	}
	if opts.SandboxProbe == nil {
		opts.SandboxProbe = agentSandboxProbe
	}
	if opts.ReadSandboxStatus == nil {
		opts.ReadSandboxStatus = sandboxStatusPort
	}
	if opts.CheckAgyHooks == nil {
		opts.CheckAgyHooks = func(o doctor.Options) doctor.Check { return checkAgyHooks(o) }
	}
	if opts.FixAgyHooks == nil {
		opts.FixAgyHooks = fixAgyHooks
	}
}

// sandboxStatusPort adapts the root's richer persisted record to the doctor shape.
func sandboxStatusPort(dir string) map[string]doctor.SandboxStatus {
	root := readAgentSandboxStatus(dir)
	out := make(map[string]doctor.SandboxStatus, len(root))
	for k, v := range root {
		out[k] = doctor.SandboxStatus{At: v.At, AgentStatus: v.AgentStatus}
	}
	return out
}

// Node-owned Claude plugin status/fix wiring. The state classification and
// report projection live in machineops/doctor.

func doctorClaudePlugin(ctx context.Context, lang i18n.Lang, fix bool) (doctor.Check, bool, bool) {
	if !fix {
		if st := cachedClaudePluginStatus(); st != nil {
			return doctor.FormatClaudePluginCheck(lang, *st, nil, false)
		}
	}
	return doctor.CheckClaudePlugin(ctx, lang, fix, ClaudePluginManager(nil).Do)
}

func doctorClaudePluginReadOnly(_ context.Context, lang i18n.Lang, _ bool) (doctor.Check, bool, bool) {
	st := cachedClaudePluginStatus()
	if st == nil {
		return doctor.Check{}, false, false
	}
	return doctor.FormatClaudePluginCheck(lang, *st, nil, false)
}

func cachedClaudePluginStatus() *proto.ClaudePlugin {
	if k := claudePluginKeeper.Load(); k != nil {
		if st := k.Status(); st != nil {
			return st
		}
	}
	if st, err := claudeplugin.ReadStatus(ClaudePluginManager(nil).DataDir); err == nil && st != nil {
		return st
	}
	return nil
}

// doctorOptions are the places this node looks at: the directory and program it writes its generated files for, the
// sockets it serves, and the user's Claude Code settings (read, never written).
func (n *Node) doctorOptions() doctor.Options {
	if n.doctorAt != nil {
		opts := n.doctorAt()
		ensureDoctorPorts(&opts)
		return opts
	}
	opts := doctor.Options{
		Dir: n.dir, Bin: n.bin,
		NodeSock: nodeclient.SocketPath(), RuntimeSock: RuntimeSocketPath(), HerdrSock: herdr.SocketPath(),
		ClaudeConfigDir: nodeclient.ClaudeDir(n.home), ClaudeVersion: claudeVersion, ClaudeProbe: claudeProbe,
		Orca:          func(ctx context.Context) proto.Engine { return orcaEngine(ctx, orcaClient()) },
		SessionRoutes: n.sessionRoutesCheckIn,
		CodexHooks: func(ctx context.Context, lang i18n.Lang) (doctor.Check, bool) {
			return doctor.CodexHooksCheck(ctx, lang, codexHookSource{n: n})
		},
		ClaudePlugin: doctorClaudePluginReadOnly,
	}
	if n.agyInstalled() {
		opts.AgyHooksFile = n.agyHooksFile()
	}
	// Inspect the node's LaunchAgent, Antigravity hooks, and legacy Antigravity agents, leaving them unchanged inside the node.
	doctor.UseLaunchd(&opts, n.home)
	opts.InsideNode = true
	if runtime.GOOS != "windows" {
		opts.Preflight = n.preflightIn
	}
	if runtime.GOOS == "linux" {
		opts.MemoryProtection = doctor.CheckMemoryProtection
	}
	ensureDoctorPorts(&opts)
	return opts
}

func (n *Node) doctor(ctx context.Context, params json.RawMessage, fix bool) (any, error) {
	var a struct {
		Fix       bool   `json:"fix"`
		Preflight *bool  `json:"preflight"`
		Locale    string `json:"locale"`
	}
	if len(params) > 0 {
		if err := json.Unmarshal(params, &a); err != nil {
			return nil, errors.New("bad node.doctor params")
		}
	}
	opts := n.doctorOptions()
	opts.Fix = fix || a.Fix
	opts.Lang = i18n.Resolve(a.Locale).Or(i18n.Default)
	if a.Preflight != nil && !*a.Preflight {
		opts.Preflight = nil
	}
	return doctor.Run(ctx, opts), nil
}

func init() {
	nodeRPC("node.doctor", func(n *Node, ctx context.Context, params json.RawMessage) (any, error) {
		return n.doctor(ctx, params, false)
	})
	nodeRPC("node.doctor.fix", func(n *Node, ctx context.Context, params json.RawMessage) (any, error) {
		return n.doctor(ctx, params, true)
	})
}
