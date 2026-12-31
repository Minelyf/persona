package launchers

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/nwverse/persona/server/internal/node/agentexec"
	"github.com/nwverse/persona/server/internal/node/agentexec/agy"
	"github.com/nwverse/persona/server/internal/node/agentexec/agy/profile"
	"github.com/nwverse/persona/server/internal/node/agentexec/usagequota"
	nodeassistant "github.com/nwverse/persona/server/internal/node/assistant"
	mprobe "github.com/nwverse/persona/server/internal/node/machineops/probe"
	"github.com/nwverse/persona/server/internal/node/nodekit"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/shellcmd"
)

// launcherProbe runs the probe on this machine (a login shell, so ~/.zshrc defines the launcher).
func (n Config) Probe(ctx context.Context, name string, args ...string) (mprobe.Probe, error) {
	if proto.IsExternalLauncher(name) {
		return mprobe.Probe{}, nodeassistant.ExternalRefusal(ctx, "adapter_probe_unsupported")
	}
	if !shellcmd.NameRe.MatchString(name) {
		return mprobe.Probe{}, fmt.Errorf("invalid launcher %q", name)
	}
	if n.IsAgyRemoteCLI(name, true) { // reads the list first on a cold node: a probe's answer is kept for minutes
		name = agy.AgentName // the built-in remote row is agy itself, no command a probe could find (agyPaneLauncherQ)
	}
	listed := n.managed.Known() // before the probe: a list that arrives during it does not explain what the probe missed
	if path := n.shell.ScriptPath(ctx, name); path != "" {
		// A wrapper script on PATH is read, not run: the stubs below would not reach into it (pathlaunchers.go).
		p, err := ScriptProbeIn(path, n.home, args)
		if err != nil {
			return mprobe.Probe{}, err
		}
		return mprobe.WithSettingsEnv(p, n.home, ReadSettings), nil
	}
	ctx, cancel := context.WithTimeout(ctx, n.shell.probeTimeout)
	defer cancel()
	out, err := n.shell.output(ctx, mprobe.Script(name, args...))
	if err != nil {
		return mprobe.Probe{}, errors.Join(ctx.Err(), err)
	}
	p, ok := mprobe.ParseProbe(string(out))
	if p.File != "" { // a file on PATH the list does not have as a wrapper script (yet): read, never run
		sp, err := mprobe.ReadProbeFile(p, n.home, args, ScriptProbeIn, ScriptHead)
		if err != nil {
			return p, err
		}
		return mprobe.WithSettingsEnv(sp, n.home, ReadSettings), nil
	}
	if !ok && !listed {
		return mprobe.Probe{}, nodekit.NotReady(usagequota.ErrProbeUnseen) // it may be a launcher added in Persona, not one of the shell's
	}
	if !ok {
		return mprobe.Probe{}, usagequota.ErrProbeUnseen
	}
	return mprobe.WithSettingsEnv(p, n.home, ReadSettings), nil
}

// KeptProbe reads the shell profile cache shared by assistant and terminal starts.
type KeptProbe func(context.Context, string, ...string) (mprobe.Probe, error)

// Resolver uses the advertised family only after checking managed and local evidence.
type Resolver struct {
	cfg          Config
	registry     *agentexec.Registry
	runtimeAgent string
	kept         KeptProbe
}

func (n Config) Resolver(registry *agentexec.Registry, runtimeAgent string, kept KeptProbe) Resolver {
	return Resolver{cfg: n, registry: registry, runtimeAgent: runtimeAgent, kept: kept}
}

// agentKindOf is the kind of agent launcher name starts, as a runtime that does not have it is told (agent_type):
// what the caller said (the hub's word, from the form or a task), else a launcher kept in Persona's agent, else the
// login shell's word for it, else what its name says (launcherAgentType).
func (n Config) AgentKind(name, given string) string {
	if strings.HasPrefix(name, profile.Prefix) {
		return agy.AgentName
	}
	if given != "" {
		return given
	}
	if m, ok := n.managed.Launcher(name); ok {
		return m.AgentType()
	}
	if agent, ok := mprobe.DefaultDiscovery.AgentType(name); ok {
		return agent
	}
	return string(agentexec.FamilyForName(name))
}

// cachedProber supplies the node-side probe machinery to the cache owner.
type cachedProber struct {
	cfg  Config
	kept KeptProbe
	mprobe.ScriptFileProber
}

func (p cachedProber) Fingerprint(path string) string {
	return ScriptProbeFingerprint(path, p.cfg.home)
}
func (p cachedProber) Probe(ctx context.Context, name string) (proto.LauncherDetail, string, string, error) {
	d, err := p.kept(ctx, name)
	if err != nil {
		detail := proto.LauncherDetail{Error: err.Error()}
		if errors.Is(err, usagequota.ErrProbeUnseen) {
			detail.Agent = p.cfg.AgentKind(name, "") // discovery only; starts must check Error
		}
		return detail, "", "", err
	}
	return mprobe.LauncherDetail(d), d.File, d.FileFP, nil
}

// launcherProbeCached probes at most every 10 minutes per launcher: running one may run what it runs first (a script that
// fetches a token), so opening its page again should not repeat that. Past that it reads the kept probe (keptProbe). The
// error is the caller's or the probe's failure as it came (Error words it), so a start can tell one that ran out of time.
func (n Config) ProbeCached(ctx context.Context, name string, kept KeptProbe) (proto.LauncherDetail, error) {
	if err := ctx.Err(); err != nil {
		return proto.LauncherDetail{Error: err.Error()}, err
	}
	if proto.IsExternalLauncher(name) {
		return proto.LauncherDetail{Agent: "claude", Error: nodeassistant.ExternalRefusal(ctx, "adapter_probe_unsupported").Error()}, nil
	}
	return mprobe.DefaultLauncherCache.Lookup(ctx, name, cachedProber{cfg: n, kept: kept})
}

// Plan supplies the node's discovery evidence (managed rows,
// runtime advertisements, the cached probe) and resolves one launcher to its
// read-only adapter plan; agentexec owns purpose selection and the typed miss.
func (n Resolver) Plan(ctx context.Context, launcher proto.Launcher, purpose agentexec.LaunchPurpose) (agentexec.LaunchPlan, error) {
	if purpose == 0 {
		purpose = agentexec.HealthProbe
	}
	rules := agentexec.Rules{
		Lookup: func(_ agentexec.LaunchPurpose, l proto.Launcher) (agentexec.AdapterKey, bool) {
			return n.launcherFamilyLookup(l)
		},
		Probe: func(ctx context.Context, _ agentexec.LaunchPurpose, l proto.Launcher) (agentexec.AdapterKey, error) {
			return n.launcherFamilyProbe(ctx, l)
		},
	}
	return rules.Resolve(ctx, agentexec.LaunchRequest{Purpose: purpose, Launcher: launcher})
}

// familyForDeclaration canonicalizes an explicit family or alias through the
// live descriptor registry, with the built-in table as fallback for a Node
// assembled without the registry. Empty declarations keep the name heuristic.
func FamilyForDeclaration(registry *agentexec.Registry, declared, name string) (agentexec.Family, error) {
	if registry != nil {
		return registry.FamilyForDeclaration(declared, name)
	}
	return agentexec.FamilyForDeclaration(declared, name)
}

// launcherFamilyLookup is the deterministic precedence: an agy profile, a
// managed row's type, the built-in remote-agent row, the plain claude name,
// then a runtime advertisement. A miss sends the name to the cached probe.
func (n Resolver) launcherFamilyLookup(l proto.Launcher) (agentexec.AdapterKey, bool) {
	name := l.Name
	evidence := agentexec.LookupEvidence{
		Name:    name,
		Profile: strings.HasPrefix(name, profile.Prefix),
	}
	if m, ok := n.cfg.managed.Launcher(name); ok {
		evidence.ManagedAgent = m.AgentType()
	} else if n.cfg.LauncherRemoteAgent(name) {
		evidence.RemoteAgent = true
	} else {
		evidence.RuntimeAgent = n.runtimeAgent
	}
	family, found := agentexec.LookupFamily(evidence)
	if !found {
		return agentexec.AdapterKey{}, false
	}
	// Canonicalize declared aliases through the descriptors, but keep an
	// unfamiliar explicit family as-is: a managed provider or runtime may be a
	// custom family, and the entry that owns that launcher decides whether it
	// can start. The closed-set rejection for an explicit unknown identity
	// stays at that entry (model.run, work start), never as a Claude guess.
	if canonical, err := FamilyForDeclaration(n.registry, string(family), name); err == nil {
		family = canonical
	}
	return agentexec.AsAdapterKey(family), true
}

// launcherFamilyProbe is the discovery half: the cached probe's agent, then the
// name rule's cursor special case and the Claude-compatible default. The
// probe is inferred evidence, so a family it reports is canonicalized through
// the descriptor table without rejecting an unfamiliar name.
func (n Resolver) launcherFamilyProbe(ctx context.Context, l proto.Launcher) (agentexec.AdapterKey, error) {
	name := l.Name
	d, _ := n.cfg.ProbeCached(ctx, name, n.kept) // discovery: an unanswered probe is no agent, as before
	family := agentexec.ProbeFamily(d.Agent, name)
	if canonical, err := FamilyForDeclaration(n.registry, string(family), name); err == nil {
		family = canonical
	}
	return agentexec.AsAdapterKey(family), nil
}
