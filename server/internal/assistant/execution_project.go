package assistant

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
)

// The execution identity (docs/assistant/execution-spec.md "Execution identity"): a conversation's pick, a tier's
// candidates and a logical segment are the four dimensions, the model canonical. A launcher is only the alias that runs
// a (runtime, channel) pair: a record that names one alone (an older client, `personad launch`) is translated into its
// spec once, where it comes in, and the alias and the upstream's model id are made again where a turn goes out to a
// computer (execTurnOf). A launcher no declaration stands for (a computer's own, an external adapter) is kept as it is.

// projectTiers fills, in every tier, each candidate naming a runtime or a channel: its empty dimensions as the hub
// would run them and the alias that runs them. One naming only a launcher is kept as saved (it is read as its alias's
// spec where it runs). A combination that cannot run is refused with why.
func (s *Service) projectTiers(ctx context.Context, tiers map[string]ModelTier) error {
	var d *execDecl
	for name, t := range tiers {
		list := slices.Clone(t.list())
		changed := false
		for i, c := range list {
			if c.Runtime == "" && c.Channel == "" { // a preset that names only a launcher stays as its owner saved it
				continue
			}
			if d == nil {
				decl := s.execDecl(ctx)
				d = &decl
			}
			next, err := d.projectSpec(c.Launcher, proto.ExecutionSpec{Runtime: c.Runtime, Channel: c.Channel, Model: c.Model, Effort: c.Effort}, "")
			if err != nil {
				return err
			}
			if next.launcher == c.Launcher && next.spec.Runtime == c.Runtime && next.spec.Channel == c.Channel {
				continue
			}
			list[i].Launcher, list[i].Runtime, list[i].Channel = next.launcher, next.spec.Runtime, next.spec.Channel
			changed = true
		}
		if !changed {
			continue
		}
		if len(t.Candidates) > 0 {
			t.Candidates = list
		}
		t.setFirst(list[0])
		tiers[name] = t
	}
	return nil
}

// reprojectCandidates is list with each candidate that keeps a runtime and channel run on the alias that runs them
// now: the spec is what it runs, the launcher it was saved with only a name that may have changed since. Candidates
// without them are left as they are, and nothing is read when none has them.
func (s *Service) reprojectCandidates(ctx context.Context, list []TierCandidate) []TierCandidate {
	if !slices.ContainsFunc(list, func(c TierCandidate) bool { return c.Runtime != "" && c.Channel != "" }) {
		return list
	}
	d := s.execDecl(ctx)
	out := slices.Clone(list)
	for i, c := range out {
		if c.Runtime == "" || c.Channel == "" {
			continue
		}
		if l := d.launcherFor(c.Runtime, c.Channel); l != "" {
			out[i].Launcher = l
		}
	}
	return out
}

// projected is a record's spec and the alias that runs it.
type projected struct {
	spec     proto.ExecutionSpec
	launcher string
}

// projectSpec is the spec a record runs and its alias: with a runtime or a channel, spec with its empty dimensions
// filled as the hub would run it on machine ("" for none), refused when it cannot run or no alias runs it; with only
// a launcher, the spec that alias stands for (as given, for a launcher none stands for). The model stays as asked,
// made canonical when the channel lists it.
func (d execDecl) projectSpec(launcher string, spec proto.ExecutionSpec, machine string) (projected, error) {
	spec = spec.Trimmed()
	if spec.Runtime == "" && spec.Channel == "" {
		got, ok := d.specOfLauncher(launcher, spec.Model, spec.Effort)
		if !ok {
			return projected{spec: spec, launcher: launcher}, nil
		}
		if got.Model != "" {
			got.Model = d.judge(got, "").spec.Model
		}
		return projected{spec: got, launcher: launcher}, nil
	}
	v := d.resolve(spec, machine)
	if v.blocked() {
		return projected{}, v.err()
	}
	if v.launcher == "" {
		return projected{}, i18n.Err("assistant-execution.err_no_alias", i18n.Args{"runtime": v.spec.Runtime, "channel": v.spec.Channel})
	}
	return projected{spec: v.spec, launcher: v.launcher}, nil
}

// projectPick is in as the spec it runs on the conversation's computer, with the alias that runs it there
// (projectSpec): the model stays canonical, never the upstream's id.
func (s *Service) projectPick(ctx context.Context, sid, machine string, in proto.ModelPick) (proto.ModelPick, error) {
	if proto.IsExternalLauncher(in.Launcher) {
		return in, nil
	}
	on := ""
	if in.Runtime != "" || in.Channel != "" {
		on = s.logicalExecutionMachine(ctx, s.conversationMachine(ctx, sid, machine), sid)
	}
	p, err := s.execDecl(ctx).projectSpec(in.Launcher, proto.ExecutionSpec{Runtime: in.Runtime, Channel: in.Channel, Model: in.Model, Effort: in.Effort}, on)
	if err != nil {
		return in, err
	}
	in.Launcher, in.Runtime, in.Channel, in.Model, in.Effort = p.launcher, p.spec.Runtime, p.spec.Channel, p.spec.Model, p.spec.Effort
	return in, nil
}

// execOut is a spec as a turn on it goes out to a computer.
type execOut struct {
	turn     proto.ExecTurn
	launcher string // the alias that runs it
	folded   bool   // the effort is the wire model's suffix: the runtime gets none of its own
}

// execTurnOf is what a turn on spec goes out to a computer as: the alias that runs it, and the model id and effort the
// runtime gets, beside the spec itself (proto.ExecTurn). false when spec names no runtime and channel, no alias runs
// it, or it no longer runs (the send's own checks then answer): the record's own launcher, model and effort go out.
func (d execDecl) execTurnOf(spec proto.ExecutionSpec) (execOut, bool) {
	spec = spec.Trimmed()
	if spec.Runtime == "" || spec.Channel == "" {
		return execOut{}, false
	}
	v := d.judge(spec, "")
	launcher := d.launcherFor(spec.Runtime, spec.Channel)
	if launcher == "" || v.blocked() {
		return execOut{}, false
	}
	out := execOut{turn: proto.ExecTurn{Spec: v.spec, WireEffort: v.wireEffort}, launcher: launcher, folded: v.folded}
	if spec.Model != "" {
		out.turn.WireModel = v.wireModel
	} else {
		out.turn.Spec.Model = "" // the alias's own default model
	}
	return out, true
}

// withExecTurn puts the turn pick runs into p, a send's or warm's params, when pick is a spec (execTurnOf): "exec",
// and the alias as the launcher with the upstream's model and effort beside it, for a computer that reads only those.
// It is pick as it goes out: its launcher the alias, its model the upstream's id. Any other pick is returned unchanged.
func (s *Service) withExecTurn(ctx context.Context, p map[string]any, pick modelPick) modelPick {
	if pick.Runtime == "" && pick.Channel == "" {
		return pick // not a spec: nothing to project, and no declarations to read
	}
	effort, _ := p["effort"].(string)
	spec := proto.ExecutionSpec{Runtime: pick.Runtime, Channel: pick.Channel, Model: pick.Model, Effort: effort}
	out, ok := s.execDeclStored(ctx).execTurnOf(spec)
	if !ok {
		out, ok = s.execDecl(ctx).execTurnOf(spec) // a computer's own channel: its reported launchers
	}
	if !ok {
		return pick
	}
	p["exec"] = out.turn
	p["launcher"], pick.Launcher = out.launcher, out.launcher
	if out.turn.WireModel != "" {
		pick.Model = out.turn.WireModel
	}
	switch {
	case out.folded:
		delete(p, "effort")
	case out.turn.WireEffort != "":
		p["effort"] = out.turn.WireEffort
	}
	return pick
}

// withBindingTurn does for a start or message that runs on launcher with model and effort (a configured purpose, a
// default, a launcher-only pick: finishModel) what withExecTurn does for a spec pick: "exec", the spec they stand
// for with its model canonical. Only an effort the channel takes as the model id's suffix changes what goes out (the
// suffixed id as the model, no effort of the runtime's own: docs/assistant/execution-spec.md "ValidateCombination"); the
// launcher, model and effort beside it are otherwise left as they are. A launcher no declaration stands for, or a
// combination that no longer runs, is left alone.
func (s *Service) withBindingTurn(ctx context.Context, p map[string]any, launcher, model, effort string) {
	d := s.execDeclStored(ctx)
	spec, ok := d.specOfLauncher(launcher, model, effort)
	if !ok && s.reportedLauncher(ctx, launcher) {
		d = s.execDecl(ctx)
		spec, ok = d.specOfLauncher(launcher, model, effort)
	}
	if !ok {
		return
	}
	out, ok := d.execTurnOf(spec)
	if !ok {
		return
	}
	p["exec"] = out.turn
	if out.folded && out.turn.WireModel != "" {
		p["model"] = out.turn.WireModel
		delete(p, "effort")
	}
}

// specSwitchRequest is p with its spec and alias (projectSpec) on its target computer: a switch that names a runtime
// or a channel runs that spec, one that names only a launcher the spec it stands for. A switch to a launcher no
// declaration stands for (an external adapter, a computer's own) is p as it is.
func (s *Service) specSwitchRequest(ctx context.Context, p logicalSwitchRequest) (logicalSwitchRequest, error) {
	p.Launcher, p.Runtime, p.Channel = strings.TrimSpace(p.Launcher), strings.TrimSpace(p.Runtime), strings.TrimSpace(p.Channel)
	if proto.IsExternalLauncher(p.Launcher) || p.Launcher == "" && p.Runtime == "" && p.Channel == "" {
		return p, nil
	}
	on := ""
	if p.Runtime != "" || p.Channel != "" {
		on = p.MachineID
	}
	got, err := s.execDecl(ctx).projectSpec(p.Launcher, proto.ExecutionSpec{Runtime: p.Runtime, Channel: p.Channel, Model: p.Model, Effort: p.Effort}, on)
	if err != nil {
		return p, &rpc.Error{Code: CodeBadRequest, Message: err.Error(), Data: json.RawMessage(`{"delivered":"none"}`)}
	}
	p.Launcher, p.Runtime, p.Channel, p.Model, p.Effort = got.launcher, got.spec.Runtime, got.spec.Channel, got.spec.Model, got.spec.Effort
	return p, nil
}

// withSwitchExec puts the turn a switch's target segment runs into params (assistant.segment.prepare / receipt), as
// withExecTurn does for a send: "exec", and the upstream's model and effort beside the alias.
func (s *Service) withSwitchExec(ctx context.Context, params map[string]any, p logicalSwitchRequest) {
	out, ok := s.execDecl(ctx).execTurnOf(proto.ExecutionSpec{Runtime: p.Runtime, Channel: p.Channel, Model: p.Model, Effort: p.Effort})
	if !ok {
		return
	}
	params["exec"] = out.turn
	if out.turn.WireModel != "" {
		params["model"] = out.turn.WireModel
	}
	switch {
	case out.folded:
		delete(params, "effort")
	case out.turn.WireEffort != "":
		params["effort"] = out.turn.WireEffort
	}
}

// verdicts are the catalog's verdicts on machine (proto.ExecutionCatalog.Verdicts): every pair the declarations run,
// once per model its channel lists, else once with the model and effort of the alias that runs it (none: the
// runtime's own default), worded in lang.
func (d execDecl) verdicts(machine string, lang i18n.Lang) []proto.CombinationVerdict {
	out := []proto.CombinationVerdict{}
	for _, p := range d.pairs() {
		base := proto.ExecutionSpec{Runtime: p.runtime, Channel: p.channel}
		baseVerdict := d.judge(base, machine)
		if baseVerdict.blocked() {
			baseVerdict.alternatives = d.alternatives(baseVerdict.spec, machine)
			out = append(out, baseVerdict.wire(lang))
			continue
		}
		models := d.channels[p.channel].Models
		if len(models) == 0 {
			spec := base
			if a, ok := d.alias(d.launcherFor(p.runtime, p.channel)); ok {
				spec.Model, spec.Effort = a.spec.Model, a.spec.Effort
			}
			v := d.judge(spec, machine)
			if v.blocked() {
				v.alternatives = d.alternatives(v.spec, machine)
			}
			out = append(out, v.wire(lang))
			continue
		}
		for _, m := range models {
			efforts := m.Efforts
			if len(efforts) == 0 {
				efforts = []string{m.DefaultEffort}
			}
			for _, e := range efforts {
				spec := base
				spec.Model, spec.Effort = m.Canonical, e
				v := d.judge(spec, machine)
				if v.blocked() {
					v.alternatives = d.alternatives(v.spec, machine)
				}
				out = append(out, v.wire(lang))
			}
		}
	}
	return out
}

// reportedLauncher says whether a computer's last reported launchers (the hub's copy, launchersZshrcKey) name one
// called name. It lists no devices: a start or message on a launcher no computer reported and the hub does not
// keep reads only the hub's own declarations (withBindingTurn), so the node calls a start makes stay as they were.
func (s *Service) reportedLauncher(ctx context.Context, name string) bool {
	st := &s.models
	st.zshrcMu.Lock()
	seen := st.zshrc
	st.zshrcMu.Unlock()
	if seen == nil {
		if store := s.store(); store != nil {
			_, _ = memoSetting(ctx, store, launchersZshrcKey, &seen)
		}
	}
	for _, list := range seen {
		if slices.ContainsFunc(list, func(l proto.Launcher) bool { return l.Name == name }) {
			return true
		}
	}
	return false
}
