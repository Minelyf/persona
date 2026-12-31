package launchers

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/nwverse/persona/server/internal/node/agentexec"
	"github.com/nwverse/persona/server/internal/node/agentexec/modelswitch"
	"github.com/nwverse/persona/server/internal/node/agentexec/termhost/hostproc"
	nodeassistant "github.com/nwverse/persona/server/internal/node/assistant"
	"github.com/nwverse/persona/server/internal/osproc"
	"github.com/nwverse/persona/server/internal/proto"
	"golang.org/x/sync/singleflight"
)

// The models a launcher's agent offers, for "New Agent"'s model picker (docs/assistant/model-config.md "Choosing a model for a new Agent"): the
// list its own /model menu shows. That list is in no config file — settings.json and config.toml hold the default
// model and the gateway; the CLI makes the list from its aliases and what the gateway's /models answers — so the node
// asks the CLI itself, run the way the launcher runs it. Each CLI has a source that knows how (model_adapters.go); this
// file picks it once, keeps its answer and sets its deadline. Nothing is sent to a model.

// ModelsTTL: a list is kept this long per launcher (and managed launcher's settings); refresh skips it.
const ModelsTTL = 10 * time.Minute

// ModelsStale: a list older than ModelsTTL but younger than this is still answered at once, while the CLI
// is asked again in the background for the next ask (#1501): asking takes seconds (the login shell, the CLI's start,
// the gateway's /models) and the picker would wait for it every ten minutes. A changed launcher has a new key
// (catalogFingerprint), so it is never answered with its old list.
const ModelsStale = 24 * time.Hour

// ModelsTimeout covers a slow ~/.zshrc, the CLI's start and the gateway's /models.
const ModelsTimeout = 45 * time.Second

var launcherModelsCache = struct {
	sync.Mutex
	at     map[string]time.Time
	got    map[string]proto.LauncherModels
	flight singleflight.Group
}{at: map[string]time.Time{}, got: map[string]proto.LauncherModels{}}

// catalogModels asks the source of the CLI launcher name runs, or answers with what it kept of it. Which CLI that is
// decides nothing here.
func (n Config) CatalogModels(ctx context.Context, sources *agentexec.Registry, name, agent string, refresh bool, changed func()) (proto.LauncherModels, error) {
	source, ok := sources.ModelCatalogs.Lookup(agentexec.AsAdapterKey(agentexec.Family(agent)))
	if !ok {
		return WithLocalDefault(ctx, sources, name, false, proto.LauncherModels{Agent: agent, Models: []proto.AgentModel{}}), nil
	}
	ask := agentexec.CatalogAsk{Launcher: name, Refresh: refresh}
	if scoped, ok := source.(agentexec.ScopedCatalog); ok {
		ask.Scope = scoped.Scope(ctx, name)
	}
	if ask.Scope.Unkept {
		answer, err := source.Models(ctx, ask)
		return answer.Models, err
	}
	key := n.home + "\x00" + name + "\x00" + agent + "\x00" + n.CatalogFingerprint(name) + ask.Scope.Key
	var notify bool
	stored := func() {
		if notify {
			changed()
		}
	}
	res, err := ReadModels(key, refresh, stored, func() (proto.LauncherModels, error) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), ModelsTimeout)
		defer cancel()
		answer, err := source.Models(ctx, ask)
		if errors.Is(err, agentexec.ErrCatalogSilent) {
			err = fmt.Errorf("%s 在 %d 秒内没有给出模型列表", name, int(ModelsTimeout.Seconds()))
		}
		notify = answer.Notify
		return answer.Models, err
	})
	if err != nil {
		fallback, ok := source.(agentexec.CatalogFallback)
		if !ok || ctx.Err() != nil {
			return proto.LauncherModels{}, err
		}
		retry := fallback.Fallback(ctx, ask, err)
		if retry == nil {
			return proto.LauncherModels{}, err
		}
		if res, ok = retryLauncherModels(ctx, key, refresh, retry, changed); !ok {
			return proto.LauncherModels{}, err
		}
	}
	return WithLocalDefault(ctx, sources, name, false, res), nil
}

// retryLauncherModels reads a list from its source's second place. It is answered and not kept: the CLI is asked first
// again next time, and the list kept under key goes when it was to be refreshed or is too old to show.
func retryLauncherModels(ctx context.Context, key string, refresh bool, retry agentexec.CatalogRetry, changed func()) (proto.LauncherModels, bool) {
	_, seen, _ := CachedModels(key)
	got := launcherModelsCache.flight.DoChan("retry\x00"+retry.Key(), func() (any, error) {
		answer, err := retry.Models(context.WithoutCancel(ctx))
		if err != nil {
			return nil, err
		}
		if refresh || time.Since(seen) >= ModelsStale {
			DiscardModels(key, seen)
		}
		if answer.Notify {
			changed()
		}
		return answer.Models, nil
	})
	select {
	case r := <-got:
		res, ok := r.Val.(proto.LauncherModels)
		return res, ok && r.Err == nil
	case <-ctx.Done():
		return proto.LauncherModels{}, false
	}
}

func ReadModels(key string, refresh bool, onStore func(), load func() (proto.LauncherModels, error)) (proto.LauncherModels, error) {
	cached, at, ok := CachedModels(key)
	ask := func() (any, error) {
		res, err := load()
		if err != nil {
			return nil, err
		}
		StoreModels(key, time.Now(), res)
		if onStore != nil {
			onStore()
		}
		return res, nil
	}
	if ok && !refresh {
		switch age := time.Since(at); {
		case age < ModelsTTL:
			return cached, nil
		case age < ModelsStale:
			// The kept list now, a fresh one for the next ask; an ask already running is joined, not repeated. A failed
			// one leaves the kept list as it was.
			launcherModelsCache.flight.DoChan(key, ask)
			return cached, nil
		}
	}
	v, err, _ := launcherModelsCache.flight.Do(key, ask)
	if err != nil {
		return proto.LauncherModels{}, err
	}
	return v.(proto.LauncherModels), nil
}

// withLocalDefault completes a list with what its CLI's own configuration on this computer selects. connected: a
// runtime gave the list.
func WithLocalDefault(ctx context.Context, sources *agentexec.Registry, name string, connected bool, res proto.LauncherModels) proto.LauncherModels {
	source, _ := sources.ModelCatalogs.Lookup(agentexec.AsAdapterKey(agentexec.Family(res.Agent)))
	configured, ok := source.(agentexec.DefaultingCatalog)
	if !ok {
		res.LocalDefault = nil
		return res
	}
	return configured.LocalDefault(ctx, agentexec.CatalogListed{Launcher: name, Connected: connected, Models: res})
}

// CachedModels reads the last complete observation without starting a CLI.
func CachedModels(key string) (proto.LauncherModels, time.Time, bool) {
	launcherModelsCache.Lock()
	defer launcherModelsCache.Unlock()
	models, ok := launcherModelsCache.got[key]
	return models, launcherModelsCache.at[key], ok
}

// StoreModels publishes a list and its observation time as one change.
func StoreModels(key string, at time.Time, models proto.LauncherModels) {
	launcherModelsCache.Lock()
	defer launcherModelsCache.Unlock()
	if len(launcherModelsCache.got) > 64 {
		launcherModelsCache.at, launcherModelsCache.got = map[string]time.Time{}, map[string]proto.LauncherModels{}
	}
	launcherModelsCache.at[key], launcherModelsCache.got[key] = at, models
}

// DiscardModels cannot drop a newer list that arrived during a fallback.
func DiscardModels(key string, seen time.Time) {
	launcherModelsCache.Lock()
	defer launcherModelsCache.Unlock()
	if at, ok := launcherModelsCache.at[key]; ok && at.Equal(seen) {
		delete(launcherModelsCache.at, key)
		delete(launcherModelsCache.got, key)
	}
}

func (n Config) CatalogFingerprint(launcher string) string {
	l, ok := n.managed.Catalog(launcher)
	return modelswitch.CatalogFingerprintBytes(l, ok)
}

// CursorModel maps the selected effort to an ID supported by this catalog.
func CursorModel(cached proto.LauncherModels, model, effort string) (string, error) {
	for _, m := range cached.Models {
		if m.ID != model || (len(m.EffortOptions) == 0 && len(m.EffortModels) == 0) {
			continue
		}
		want := cmp.Or(effort, m.DefaultEffort)
		if concrete := agentexec.CursorEffortModel(m, want); concrete != "" {
			return concrete, nil
		}
		if effort != "" {
			return "", fmt.Errorf("Cursor model %q does not offer effort %q", model, effort)
		}
		for _, level := range []string{"high", "medium", "xhigh", "max", "low", "minimal", "none"} {
			if concrete := agentexec.CursorEffortModel(m, level); concrete != "" {
				return concrete, nil
			}
		}
	}
	return model, nil
}

// CatalogAgent resolves the family without running a CLI. An empty result
// means the runtime or a live probe must identify the launcher.
func (n Config) CatalogAgent(name, agentType string) string {
	switch {
	case agentType != "":
		return agentType
	case name == "claude":
		return "claude"
	case name == "traex":
		return "traex"
	}
	if m, ok := n.managed.Launcher(name); ok {
		return m.AgentType()
	}
	if kind := n.AgentKind(name, ""); kind == "agy" || kind == "cursor" {
		return kind
	}
	return ""
}

// CatalogCommand builds the model probe for a direct managed launch or the host's login shell.
func (n Config) CatalogCommand(ctx context.Context, c agentexec.CatalogCommand, shell, flag string) *exec.Cmd {
	var cmd *exec.Cmd
	env := c.Env
	if c.Managed != "" {
		cmd = exec.CommandContext(ctx, n.bin, append([]string{"launch", c.Managed}, c.Args...)...)
		env = append(slices.Clone(env), ManagedModelProbeEnv+"=1")
	} else {
		if runtime.GOOS == "windows" {
			cmd = hostproc.ShellCLICommand(ctx, shell, c.Script, c.Args, func(string) string { return flag })
		} else {
			cmd = exec.CommandContext(ctx, shell, append([]string{flag, c.Script, "persona"}, c.Args...)...)
		}
	}
	cmd.Dir = c.Dir
	if len(env) > 0 {
		cmd.Env = append(modelswitch.WithoutEnv(cmd.Environ(), EnvNames(env)), env...)
	}
	osproc.KillGroupOnCancel(cmd)
	return cmd
}

// ManagedRun describes the arguments and effective environment of a managed model probe.
func ManagedRun(m proto.ManagedLauncher) agentexec.LauncherRun {
	env := ManagedEnv(m)
	argv := ManagedLaunchArgv(m.AgentType(), nil, m.Args, m.CodexProvider, m.Model, env, "")
	return agentexec.LauncherRun{Agent: m.AgentType(), Args: argv[1:], Env: nodeassistant.EnvListToMap(env),
		Shell: nodeassistant.EnvListToMap(modelswitch.WithoutEnv(os.Environ(), modelswitch.EnvClearFor(m)))}
}
