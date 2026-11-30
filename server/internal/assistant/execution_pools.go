package assistant

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/lazyre"
	"github.com/nwverse/persona/server/internal/proto"
)

// Execution pools (docs/assistant/execution-pools.md): a named capability pool bundles member computers, ordered
// ExecutionSpec candidates, and an optional concurrency cap behind one stable ID.
//
// Legacy compatibility & automatic migration:
//   - No SQL migration inserts seed rows (preserving the empty-table invariant for db.CopyTables).
//   - On read, tiers of the active model profile and configured direct-API model_config.* purposes are lazily
//     synthesized into ExecutionPool views unless a pool with the same ID, alias, or legacy_ref has been materialized
//     in execution.pools.
//   - Saving a pool (including editing a lazily synthesized pool) materializes it in execution.pools without mutating
//     model_profiles or model_config.*, so older clients and in-flight task_plans continue working unchanged.
//   - Every change appends a rollback point (up to maxPoolPoints), and rollbacks are themselves undoable.

const (
	execPoolsKey       = "execution.pools"        // []storedExecutionPool
	execPoolStateKey   = "execution.pools.state"  // execPoolState
	execPoolLedgerKey  = "execution.pools.ledger" // []ledgerExecutionPool
	execPoolSlotsKey   = "execution.pools.slots"  // proto.ExecutionPoolDefaultSlots
	maxExecPools       = 64
	maxPoolPoints      = 10
	maxPoolCandidates  = 6
	maxPoolAliases     = 8
	maxPoolMachines    = 64
	maxPoolConcurrency = 1000
	poolNameLimit      = 60
	poolDescLimit      = 240
	execPoolFresh      = 5 * time.Second
)

var execPoolIDPattern = lazyre.New(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// reservedPoolIDs are the path words under /api/v1/execution/pools/: a pool called one could not be saved at its own
// address (PUT .../slots is the default slots').
var reservedPoolIDs = []string{"slots", "rollback", "resolve"}

// validPoolID: id can be a pool's id.
func validPoolID(id string) bool {
	return execPoolIDPattern.MatchString(id) && !slices.Contains(reservedPoolIDs, id)
}

var (
	errPoolRevision   = errors.New("execution pool catalog revision mismatch")
	errPoolNotFound   = errors.New("no such execution pool")
	errPoolNoRollback = errors.New("no execution pool rollback point")
)

func poolErr(err error) error {
	switch {
	case errors.Is(err, errPoolRevision):
		return i18n.Err("assistant-execution.err_pool_revision")
	case errors.Is(err, errPoolNotFound):
		return i18n.Err("assistant-execution.err_pool_not_found")
	case errors.Is(err, errPoolNoRollback):
		return i18n.Err("assistant-execution.err_pool_no_rollback")
	}
	return err
}

// storedExecutionPool is the persisted record of a materialized pool.
type storedExecutionPool struct {
	proto.ExecutionPoolConfig
}

// execPoolBook caches materialized pools for reads; any write updates it immediately.
type execPoolBook struct {
	mu      sync.Mutex
	fetched time.Time
	list    []storedExecutionPool
}

func (b *execPoolBook) set(list []storedExecutionPool) {
	b.mu.Lock()
	b.list = slices.Clone(list)
	b.fetched = time.Now()
	b.mu.Unlock()
}

func (b *execPoolBook) invalidate() {
	b.mu.Lock()
	b.fetched = time.Time{}
	b.list = nil
	b.mu.Unlock()
}

func (s *Service) poolCatalog(ctx context.Context) ([]storedExecutionPool, bool) {
	b := &s.execPools
	b.mu.Lock()
	if !b.fetched.IsZero() && time.Since(b.fetched) < execPoolFresh {
		list := slices.Clone(b.list)
		b.mu.Unlock()
		return list, true
	}
	b.mu.Unlock()
	list, err := s.readPoolCatalog(ctx)
	if err != nil {
		s.logf("execution: read %s: %v", execPoolsKey, err)
		return nil, false
	}
	b.set(list)
	return list, true
}

func (s *Service) readPoolCatalog(ctx context.Context) ([]storedExecutionPool, error) {
	st := s.store()
	if st == nil {
		return nil, nil
	}
	var list []storedExecutionPool
	if _, err := st.Setting(ctx, execPoolsKey, &list); err != nil {
		return nil, err
	}
	return list, nil
}

type execPoolPoint struct {
	Revision int64                   `json:"revision"`
	At       time.Time               `json:"at"`
	Action   string                  `json:"action"`
	Pool     proto.ExecutionPoolID   `json:"pool,omitempty"`
	IDs      []proto.ExecutionPoolID `json:"ids"`
}

type execPoolState struct {
	Revision int64           `json:"revision"`
	Points   []execPoolPoint `json:"points,omitempty"`
}

type ledgerExecutionPool struct {
	storedExecutionPool
	Point int64 `json:"point"`
}

type execPoolRecords struct {
	catalog []storedExecutionPool
	state   execPoolState
	ledger  []ledgerExecutionPool
}

func (s *Service) readPoolRecords(ctx context.Context) (execPoolRecords, error) {
	var r execPoolRecords
	st := s.store()
	if st == nil {
		return r, nil
	}
	var err error
	if r.catalog, err = s.readPoolCatalog(ctx); err != nil {
		return r, err
	}
	for key, out := range map[string]any{execPoolStateKey: &r.state, execPoolLedgerKey: &r.ledger} {
		if _, err := st.Setting(ctx, key, out); err != nil {
			return r, err
		}
	}
	return r, nil
}

func (r *execPoolRecords) point(now time.Time, action string, poolID proto.ExecutionPoolID) {
	p := execPoolPoint{Revision: r.state.Revision, At: now, Action: action, Pool: poolID, IDs: []proto.ExecutionPoolID{}}
	for _, item := range r.catalog {
		p.IDs = append(p.IDs, item.ID)
		r.ledger = append(r.ledger, ledgerExecutionPool{storedExecutionPool: item, Point: p.Revision})
	}
	r.state.Points = append(r.state.Points, p)
	if n := len(r.state.Points) - maxPoolPoints; n > 0 {
		r.state.Points = slices.Delete(r.state.Points, 0, n)
	}
	r.keepPoints()
	r.state.Revision++
}

func (r *execPoolRecords) keepPoints() {
	kept := map[int64]bool{}
	for _, p := range r.state.Points {
		kept[p.Revision] = true
	}
	r.ledger = slices.DeleteFunc(r.ledger, func(item ledgerExecutionPool) bool { return !kept[item.Point] })
}

func (r *execPoolRecords) restore(i int, now time.Time) []storedExecutionPool {
	p := r.state.Points[i]
	out := []storedExecutionPool{}
	for _, item := range r.ledger {
		if item.Point == p.Revision {
			cp := item.storedExecutionPool
			cp.Updated = now
			out = append(out, cp)
		}
	}
	r.state.Points = slices.Delete(r.state.Points, i, i+1)
	r.keepPoints()
	return out
}

func (s *Service) storePoolRecords(ctx context.Context, r execPoolRecords) error {
	st := s.store()
	if st == nil {
		return errors.New("settings store is unavailable")
	}
	catalog, ledger := r.catalog, r.ledger
	if catalog == nil {
		catalog = []storedExecutionPool{}
	}
	if ledger == nil {
		ledger = []ledgerExecutionPool{}
	}
	if err := putSettingsTogether(ctx, st, map[string]any{
		execPoolsKey:      catalog,
		execPoolStateKey:  r.state,
		execPoolLedgerKey: ledger,
	}); err != nil {
		return err
	}
	s.execPools.set(catalog)
	return nil
}

// putSettingsTogether writes values in one transaction where the store has one (the database does), so a change that
// spans settings is never half kept; a store without one writes them in key order and stops at the first failure.
func putSettingsTogether(ctx context.Context, st Store, values map[string]any) error {
	if batch, ok := st.(interface {
		PutSettings(context.Context, map[string]any) error
	}); ok {
		return batch.PutSettings(ctx, values)
	}
	for _, k := range slices.Sorted(maps.Keys(values)) {
		if err := st.PutSetting(ctx, k, values[k]); err != nil {
			return err
		}
	}
	return nil
}

// poolCandidates returns the pool's ordered candidates, falling back to its flat candidate-0 fields.
func poolCandidates(p proto.ExecutionPoolConfig) []proto.ExecutionPoolCandidate {
	if len(p.Candidates) > 0 {
		return slices.Clone(p.Candidates)
	}
	return []proto.ExecutionPoolCandidate{{
		Spec:           p.Spec,
		Launcher:       p.Launcher,
		Speed:          p.Speed,
		PermissionMode: p.PermissionMode,
	}}
}

// normalizePoolConfig canonicalizes flat/candidate fields, trims slices, and applies safe defaults.
func normalizePoolConfig(in proto.ExecutionPoolConfig) proto.ExecutionPoolConfig {
	out := in
	out.ID = proto.ExecutionPoolID(strings.TrimSpace(out.ID.String()))
	out.Name = strings.TrimSpace(out.Name)
	out.Description = strings.TrimSpace(out.Description)
	if out.Kind == "" {
		out.Kind = proto.ExecutionPoolNode
	}
	if out.Kind == proto.ExecutionPoolNode && out.MemberMode == "" {
		if len(out.Machines) > 0 {
			out.MemberMode = proto.PoolMembersExplicit
		} else {
			out.MemberMode = proto.PoolMembersAutoMatching
		}
	}
	if out.Kind == proto.ExecutionPoolAPI {
		out.MemberMode = ""
	}
	out.Machines = cleanUniqueStrings(out.Machines)
	out.Aliases = cleanUniqueStrings(out.Aliases)
	out.Aliases = slices.DeleteFunc(out.Aliases, func(a string) bool { return a == out.ID.String() })

	out.Spec = out.Spec.Trimmed()
	out.Launcher = strings.TrimSpace(out.Launcher)
	out.Speed = strings.TrimSpace(out.Speed)
	out.PermissionMode = strings.TrimSpace(out.PermissionMode)

	var cands []proto.ExecutionPoolCandidate
	if len(out.Candidates) > 0 {
		for _, c := range out.Candidates {
			cands = append(cands, proto.ExecutionPoolCandidate{
				Spec:           c.Spec.Trimmed(),
				Launcher:       strings.TrimSpace(c.Launcher),
				Speed:          strings.TrimSpace(c.Speed),
				PermissionMode: strings.TrimSpace(c.PermissionMode),
			})
		}
	} else {
		cands = []proto.ExecutionPoolCandidate{{
			Spec:           out.Spec,
			Launcher:       out.Launcher,
			Speed:          out.Speed,
			PermissionMode: out.PermissionMode,
		}}
	}
	// Mirror candidate 0 onto flat fields; omit Candidates slice for single-candidate pools.
	out.Spec = cands[0].Spec
	out.Launcher = cands[0].Launcher
	out.Speed = cands[0].Speed
	out.PermissionMode = cands[0].PermissionMode
	if len(cands) > 1 {
		out.Candidates = cands
	} else {
		out.Candidates = nil
	}
	return out
}

func cleanUniqueStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	var out []string
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || slices.Contains(out, s) {
			continue
		}
		out = append(out, s)
	}
	return out
}

// launcherAgrees: spec names no runtime and no channel other than launcher a's own.
func launcherAgrees(a execAlias, spec proto.ExecutionSpec) bool {
	return (spec.Runtime == "" || spec.Runtime == a.spec.Runtime) && (spec.Channel == "" || spec.Channel == a.spec.Channel)
}

func poolHasAnyTarget(c proto.ExecutionPoolCandidate) bool {
	return c.Launcher != "" || c.Spec.Runtime != "" || c.Spec.Channel != "" || c.Spec.Model != ""
}

func checkExecutionPool(in proto.ExecutionPoolConfig, existing []storedExecutionPool, decl execDecl) (proto.ExecutionPoolConfig, error) {
	p := normalizePoolConfig(in)
	idStr := p.ID.String()
	bad := func(field string) error {
		return i18n.Err("assistant-execution.err_pool_field", i18n.Args{"pool": cmp.Or(idStr, "(empty)"), "field": field})
	}
	if !validPoolID(idStr) {
		return p, i18n.Err("assistant-execution.err_pool_id", i18n.Args{"id": idStr})
	}
	if len([]rune(p.Name)) > poolNameLimit {
		return p, bad("name")
	}
	if len([]rune(p.Description)) > poolDescLimit {
		return p, bad("description")
	}
	if !p.Kind.Valid() {
		return p, bad("kind")
	}
	if p.Kind == proto.ExecutionPoolNode {
		if !p.MemberMode.Valid() {
			return p, bad("member_mode")
		}
		if len(p.Machines) > maxPoolMachines {
			return p, bad("machines")
		}
		if p.MemberMode == proto.PoolMembersExplicit && len(p.Machines) == 0 {
			return p, bad("machines")
		}
	}
	if p.MaxConcurrentTasks < 0 || p.MaxConcurrentTasks > maxPoolConcurrency {
		return p, bad("max_concurrent_tasks")
	}
	if len(p.Aliases) > maxPoolAliases {
		return p, bad("aliases")
	}
	for _, a := range p.Aliases {
		if !execPoolIDPattern.MatchString(a) {
			return p, bad("aliases")
		}
	}
	cands := poolCandidates(p)
	if len(cands) == 0 || len(cands) > maxPoolCandidates {
		return p, bad("candidates")
	}
	for i, c := range cands {
		if !poolHasAnyTarget(c) {
			return p, bad("candidates")
		}
		if c.Spec.Model != "" && !proto.ValidModelID(c.Spec.Model) {
			return p, bad("model")
		}
		if c.Speed != "" && !slices.Contains(proto.Speeds, c.Speed) {
			return p, bad("speed")
		}
		// As every other start path holds it: a mode no start takes is refused here, not by a node's CLI later.
		if c.PermissionMode != "" && !slices.Contains(proto.PermissionModes, c.PermissionMode) {
			return p, bad("permission_mode")
		}
		// A candidate starts under the launcher it names (resolvePoolCandidateVerdict), so one that also names a
		// runtime or a channel that is not its launcher's says two things: the pool would start one while it shows
		// and checks the other.
		if a, ok := decl.alias(c.Launcher); ok && !launcherAgrees(a, c.Spec) {
			return p, bad("launcher")
		}
		if p.Kind == proto.ExecutionPoolNode {
			// Native local-login channel ("native:<runtime>"): valid even before any computer reports the login online.
			if nativeRT, isNative := proto.NativeChannelRuntime(c.Spec.Channel); isNative {
				if cands[i].Spec.Runtime == "" {
					cands[i].Spec.Runtime = nativeRT
				} else if cands[i].Spec.Runtime != nativeRT {
					return p, bad("channel")
				}
				if _, ok := decl.runtimes[nativeRT]; !ok {
					return p, i18n.Err("assistant-execution.reason_runtime_unknown", i18n.Args{"runtime": nativeRT})
				}
				if cands[i].Launcher == "" {
					cands[i].Launcher = nativeRT
				}
				continue
			}
			// Fully specified (runtime, channel) without launcher: validate and project onto a concrete launcher alias.
			if c.Launcher == "" && c.Spec.Runtime != "" && c.Spec.Channel != "" {
				v := decl.resolve(c.Spec, "")
				if v.blocked() {
					return p, v.err()
				}
				cands[i].Launcher = v.launcher
				cands[i].Spec.Runtime = v.spec.Runtime
				cands[i].Spec.Channel = v.spec.Channel
			} else if c.Launcher == "" && (c.Spec.Runtime != "" || c.Spec.Channel != "" || c.Spec.Model != "") {
				// Runtime-optional or channel-optional candidate: keep unspecified dimensions empty for late
				// per-machine resolution, while validating any explicitly declared runtime/channel/model now.
				if c.Spec.Runtime != "" {
					if _, ok := decl.runtimes[c.Spec.Runtime]; !ok {
						return p, i18n.Err("assistant-execution.reason_runtime_unknown", i18n.Args{"runtime": c.Spec.Runtime})
					}
				}
				if c.Spec.Channel != "" {
					if _, isShell := proto.ShellChannelLauncher(c.Spec.Channel); !isShell {
						ch, ok := decl.channels[c.Spec.Channel]
						if !ok {
							return p, i18n.Err("assistant-execution.reason_channel_unknown", i18n.Args{"channel": c.Spec.Channel})
						}
						if c.Spec.Model != "" && len(ch.Models) > 0 {
							if _, _, listed := findModel(ch, c.Spec.Model); !listed {
								return p, i18n.Err("assistant-execution.reason_model_not_offered", i18n.Args{
									"channel": cmp.Or(ch.DisplayName, ch.Name),
									"model":   c.Spec.Model,
								})
							}
						}
					}
				}
			} else if c.Launcher != "" && (c.Spec.Runtime == "" || c.Spec.Channel == "") {
				if spec, ok := decl.specOfLauncher(c.Launcher, c.Spec.Model, c.Spec.Effort); ok {
					if cands[i].Spec.Runtime == "" {
						cands[i].Spec.Runtime = spec.Runtime
					}
					if cands[i].Spec.Channel == "" {
						cands[i].Spec.Channel = spec.Channel
					}
				}
			}
		}
	}
	p.Spec = cands[0].Spec
	p.Launcher = cands[0].Launcher
	p.Speed = cands[0].Speed
	p.PermissionMode = cands[0].PermissionMode
	if len(cands) > 1 {
		p.Candidates = cands
	} else {
		p.Candidates = nil
	}

	// Ensure no alias or ID collision with other materialized pools.
	for _, other := range existing {
		if other.ID == p.ID {
			continue
		}
		otherID := other.ID.String()
		if slices.Contains(p.Aliases, otherID) {
			return p, i18n.Err("assistant-execution.err_pool_alias_taken", i18n.Args{"alias": otherID, "pool": otherID})
		}
		if slices.Contains(other.Aliases, idStr) {
			return p, i18n.Err("assistant-execution.err_pool_alias_taken", i18n.Args{"alias": idStr, "pool": otherID})
		}
		for _, a := range p.Aliases {
			if slices.Contains(other.Aliases, a) {
				return p, i18n.Err("assistant-execution.err_pool_alias_taken", i18n.Args{"alias": a, "pool": otherID})
			}
		}
	}
	return p, nil
}

// effectivePool pairs a pool's configuration with whether it is stored in execution.pools.
type effectivePool struct {
	config       proto.ExecutionPoolConfig
	materialized bool
}

// effectiveExecutionPools returns all materialized pools plus lazily synthesized pools derived from legacy
// model_profiles tiers and direct-API model_config.* purposes. Never writes to the store.
func (s *Service) effectiveExecutionPools(ctx context.Context) []effectivePool {
	ctx = withSettingsMemo(ctx)
	stored, _ := s.poolCatalog(ctx)
	decl := s.execDecl(ctx)

	takenID := map[string]bool{}
	takenAlias := map[string]bool{}
	takenLegacyRef := map[string]bool{}
	out := make([]effectivePool, 0, len(stored)+8)

	for _, item := range stored {
		cfg := normalizePoolConfig(item.ExecutionPoolConfig)
		if cfg.Source == "" {
			cfg.Source = proto.PoolSourceExplicit
		}
		takenID[cfg.ID.String()] = true
		for _, a := range cfg.Aliases {
			takenAlias[a] = true
		}
		if cfg.LegacyRef != "" {
			takenLegacyRef[cfg.LegacyRef] = true
		}
		out = append(out, effectivePool{config: cfg, materialized: true})
	}

	// 1. Lazy auto-migration from active model_profiles tiers → node pools (auto_matching).
	if p, _, err := s.activeModelProfile(ctx); err == nil && p != nil {
		for _, tierName := range slices.Sorted(maps.Keys(p.Tiers)) {
			legacyRef := "tier:" + tierName
			if takenID[tierName] || takenAlias[tierName] || takenLegacyRef[legacyRef] {
				continue
			}
			if !validPoolID(tierName) {
				continue
			}
			tier := p.Tiers[tierName]
			rawCands := tier.list()
			cands := make([]proto.ExecutionPoolCandidate, 0, len(rawCands))
			for _, tc := range rawCands {
				spec := proto.ExecutionSpec{
					Runtime: tc.Runtime,
					Channel: tc.Channel,
					Model:   tc.Model,
					Effort:  tc.Effort,
				}.Trimmed()
				if tc.Launcher != "" && (spec.Runtime == "" || spec.Channel == "") {
					if inferred, ok := decl.specOfLauncher(tc.Launcher, spec.Model, spec.Effort); ok {
						spec.Runtime = cmp.Or(spec.Runtime, inferred.Runtime)
						spec.Channel = cmp.Or(spec.Channel, inferred.Channel)
					}
				}
				cands = append(cands, proto.ExecutionPoolCandidate{
					Spec:           spec,
					Launcher:       tc.Launcher,
					Speed:          tc.Speed,
					PermissionMode: tc.PermissionMode,
				})
			}
			var aliases []string
			for _, a := range tier.Aliases {
				a = strings.TrimSpace(a)
				if a != "" && a != tierName && execPoolIDPattern.MatchString(a) && !takenID[a] && !takenAlias[a] {
					aliases = append(aliases, a)
					takenAlias[a] = true
				}
			}
			cfg := normalizePoolConfig(proto.ExecutionPoolConfig{
				ID:          proto.ExecutionPoolID(tierName),
				Name:        tierName,
				Description: tier.Description,
				Kind:        proto.ExecutionPoolNode,
				MemberMode:  proto.PoolMembersAutoMatching,
				Candidates:  cands,
				Aliases:     aliases,
				Source:      proto.PoolSourceLegacyTier,
				LegacyRef:   legacyRef,
			})
			takenID[cfg.ID.String()] = true
			takenLegacyRef[legacyRef] = true
			out = append(out, effectivePool{config: cfg, materialized: false})
		}
	}

	// 2. Lazy auto-migration from direct-API model_config.* purposes → api pools.
	// Skip synthesizing duplicates for legacy purposes that simply mirror the configured background API slot: the
	// records saveExecutionPoolSlots wrote for it, on one of the providers that pool can be written as.
	var bgSlotSpec *proto.ExecutionSpec
	var bgSlotProviders []string
	if st := s.store(); st != nil {
		var slots proto.ExecutionPoolDefaultSlots
		if _, err := memoSetting(ctx, st, execPoolSlotsKey, &slots); err == nil && slots.Background != "" {
			for _, ep := range out {
				if ep.materialized && ep.config.ID == slots.Background && ep.config.Kind == proto.ExecutionPoolAPI {
					c0 := poolCandidates(ep.config)[0]
					spec := c0.Spec.Trimmed()
					bgSlotSpec, bgSlotProviders = &spec, s.poolProviderIDs(ctx, proto.ExecutionPoolAPI, c0)
					break
				}
			}
		}
	}
	for _, purposeID := range legacyAPIPurposes {
		legacyRef := "purpose:" + purposeID
		if takenLegacyRef[legacyRef] {
			continue
		}
		rec := s.readLegacyModelRecord(ctx, purposeID)
		provider := strings.TrimSpace(rec.Binding.Provider)
		if provider == "" {
			continue
		}
		poolID := legacyAPIPoolID(purposeID)
		if takenID[poolID] || takenAlias[poolID] {
			continue
		}
		channel := strings.TrimPrefix(provider, "launcher.")
		spec := proto.ExecutionSpec{
			Channel: channel,
			Model:   strings.TrimSpace(rec.Binding.Model),
			Effort:  strings.TrimSpace(rec.Binding.Effort),
		}
		if bgSlotSpec != nil && slices.Contains(bgSlotProviders, provider) && spec.Model == bgSlotSpec.Model && spec.Effort == bgSlotSpec.Effort {
			continue
		}
		cfg := normalizePoolConfig(proto.ExecutionPoolConfig{
			ID:          proto.ExecutionPoolID(poolID),
			Name:        purposeID,
			Description: "Auto-migrated from legacy " + purposeID + " model configuration.",
			Kind:        proto.ExecutionPoolAPI,
			Spec:        spec,
			Source:      proto.PoolSourceLegacyPurpose,
			LegacyRef:   legacyRef,
		})
		takenID[cfg.ID.String()] = true
		takenLegacyRef[legacyRef] = true
		out = append(out, effectivePool{config: cfg, materialized: false})
	}

	slices.SortFunc(out, func(a, b effectivePool) int {
		return cmp.Compare(a.config.ID, b.config.ID)
	})
	return out
}

func legacyAPIPoolID(purposeID string) string {
	slug := strings.NewReplacer(".", "-", "_", "-").Replace(strings.ToLower(strings.TrimSpace(purposeID)))
	id := "api-" + slug
	if len(id) > 32 {
		id = id[:32]
	}
	return id
}

func (s *Service) readLegacyModelRecord(ctx context.Context, purposeID string) modelRecord {
	var rec modelRecord
	st := s.store()
	if st == nil {
		return rec
	}
	if _, err := memoSetting(ctx, st, "model_config."+purposeID, &rec); err != nil {
		s.logf("execution: read legacy model_config.%s: %v", purposeID, err)
	}
	return rec
}

// lookupEffectivePool finds an effective pool by exact ID first, then by alias.
func (s *Service) lookupEffectivePool(ctx context.Context, idOrAlias string) (effectivePool, bool) {
	needle := strings.TrimSpace(idOrAlias)
	if needle == "" {
		return effectivePool{}, false
	}
	return findEffectivePool(s.effectiveExecutionPools(ctx), needle)
}

// findEffectivePool is lookupEffectivePool over pools: the one whose id is needle, else the one that keeps it as an alias.
func findEffectivePool(pools []effectivePool, needle string) (effectivePool, bool) {
	for _, p := range pools {
		if p.config.ID.String() == needle {
			return p, true
		}
	}
	for _, p := range pools {
		if slices.Contains(p.config.Aliases, needle) {
			return p, true
		}
	}
	return effectivePool{}, false
}

// saveExecutionPool creates, updates, or materializes a pool atomically with optimistic revision check.
func (s *Service) saveExecutionPool(ctx context.Context, in proto.ExecutionPoolConfig, revision *int64) (proto.ExecutionPoolConfig, error) {
	s.models.mu.Lock()
	defer s.models.mu.Unlock()

	r, err := s.readPoolRecords(ctx)
	if err != nil {
		return proto.ExecutionPoolConfig{}, err
	}
	if revision != nil && *revision != r.state.Revision {
		return proto.ExecutionPoolConfig{}, errPoolRevision
	}
	decl := s.execDecl(ctx)
	checked, err := checkExecutionPool(in, r.catalog, decl)
	if err != nil {
		return proto.ExecutionPoolConfig{}, err
	}

	now := time.Now().UTC()
	idx := slices.IndexFunc(r.catalog, func(item storedExecutionPool) bool { return item.ID == checked.ID })
	if idx < 0 && len(r.catalog) >= maxExecPools {
		return proto.ExecutionPoolConfig{}, i18n.Err("assistant-execution.err_pool_field", i18n.Args{"pool": checked.ID.String(), "field": "pools"})
	}

	// Preserve legacy_ref when materializing a previously synthesized legacy pool or updating an existing one.
	if idx >= 0 {
		checked.LegacyRef = cmp.Or(checked.LegacyRef, r.catalog[idx].LegacyRef)
	} else if legacyRef := s.detectLegacyPoolRef(ctx, checked.ID.String()); legacyRef != "" {
		checked.LegacyRef = legacyRef
	}
	checked.Source = proto.PoolSourceExplicit
	checked.Updated = now

	r.point(now, "save", checked.ID)
	stored := storedExecutionPool{ExecutionPoolConfig: checked}
	if idx >= 0 {
		r.catalog[idx] = stored
	} else {
		r.catalog = append(r.catalog, stored)
	}
	if err := s.storePoolRecords(ctx, r); err != nil {
		return proto.ExecutionPoolConfig{}, err
	}
	return checked, nil
}

func (s *Service) detectLegacyPoolRef(ctx context.Context, id string) string {
	if p, _, err := s.activeModelProfile(ctx); err == nil && p != nil {
		if _, ok := p.Tiers[id]; ok {
			return "tier:" + id
		}
	}
	for _, purposeID := range legacyAPIPurposes {
		if legacyAPIPoolID(purposeID) == id {
			return "purpose:" + purposeID
		}
	}
	return ""
}

// deleteExecutionPool removes a materialized pool (reverting to synthesized legacy view if backed by an active tier).
func (s *Service) deleteExecutionPool(ctx context.Context, id string, revision *int64) error {
	id = strings.TrimSpace(id)
	s.models.mu.Lock()
	defer s.models.mu.Unlock()

	r, err := s.readPoolRecords(ctx)
	if err != nil {
		return err
	}
	if revision != nil && *revision != r.state.Revision {
		return errPoolRevision
	}
	poolID := proto.ExecutionPoolID(id)
	idx := slices.IndexFunc(r.catalog, func(item storedExecutionPool) bool { return item.ID == poolID })
	if idx < 0 {
		return errPoolNotFound
	}
	now := time.Now().UTC()
	r.point(now, "delete", poolID)
	r.catalog = slices.Delete(r.catalog, idx, idx+1)
	return s.storePoolRecords(ctx, r)
}

// rollbackExecutionPools restores a previous rollback point (newest when revision is nil).
func (s *Service) rollbackExecutionPools(ctx context.Context, revision *int64) error {
	s.models.mu.Lock()
	defer s.models.mu.Unlock()

	r, err := s.readPoolRecords(ctx)
	if err != nil {
		return err
	}
	if len(r.state.Points) == 0 {
		return errPoolNoRollback
	}
	idx := len(r.state.Points) - 1
	if revision != nil {
		idx = slices.IndexFunc(r.state.Points, func(p execPoolPoint) bool { return p.Revision == *revision })
		if idx < 0 {
			return errPoolNoRollback
		}
	}
	now := time.Now().UTC()
	restored := r.restore(idx, now)
	r.point(now, "rollback", "")
	r.catalog = restored
	return s.storePoolRecords(ctx, r)
}

func (s *Service) executionPoolCatalogView(ctx context.Context) (proto.ExecutionPoolCatalogView, error) {
	var state execPoolState
	if st := s.store(); st != nil {
		if _, err := st.Setting(ctx, execPoolStateKey, &state); err != nil {
			return proto.ExecutionPoolCatalogView{}, err
		}
	}
	decl := s.execDecl(ctx)
	effective := s.effectiveExecutionPools(ctx)
	pools := make([]proto.ExecutionPoolView, 0, len(effective))
	for _, ep := range effective {
		pools = append(pools, s.buildExecutionPoolView(ctx, ep, decl))
	}
	rollbacks := make([]proto.ExecutionPoolRevision, 0, len(state.Points))
	for i := len(state.Points) - 1; i >= 0; i-- {
		p := state.Points[i]
		ids := slices.Clone(p.IDs)
		if ids == nil {
			ids = []proto.ExecutionPoolID{}
		}
		rollbacks = append(rollbacks, proto.ExecutionPoolRevision{
			Revision: p.Revision,
			At:       p.At,
			Action:   p.Action,
			Pool:     p.Pool,
			IDs:      ids,
		})
	}
	return proto.ExecutionPoolCatalogView{
		Revision:     state.Revision,
		Pools:        pools,
		DefaultSlots: s.effectivePoolSlots(ctx, effective),
		Rollbacks:    rollbacks,
	}, nil
}

// effectivePoolSlots resolves the 3 default pool slots (chat, background, agent), falling back to sensible
// existing pools when a slot has not been explicitly configured yet.
func (s *Service) effectivePoolSlots(ctx context.Context, effective []effectivePool) proto.ExecutionPoolDefaultSlots {
	var stored proto.ExecutionPoolDefaultSlots
	if st := s.store(); st != nil {
		if _, err := st.Setting(ctx, execPoolSlotsKey, &stored); err != nil {
			s.logf("execution: read %s: %v", execPoolSlotsKey, err)
		}
	}
	byID := make(map[proto.ExecutionPoolID]proto.ExecutionPoolConfig, len(effective))
	var firstNode, firstAPI proto.ExecutionPoolID
	for _, ep := range effective {
		byID[ep.config.ID] = ep.config
		if ep.config.Kind == proto.ExecutionPoolNode && firstNode == "" {
			firstNode = ep.config.ID
		}
		if ep.config.Kind == proto.ExecutionPoolAPI && firstAPI == "" {
			firstAPI = ep.config.ID
		}
	}
	pick := func(current proto.ExecutionPoolID, wantKind proto.ExecutionPoolKind, preferred ...proto.ExecutionPoolID) proto.ExecutionPoolID {
		if current != "" {
			if cfg, ok := byID[current]; ok && (wantKind == "" || cfg.Kind == wantKind) {
				return current
			}
		}
		for _, id := range preferred {
			if cfg, ok := byID[id]; ok && (wantKind == "" || cfg.Kind == wantKind) {
				return id
			}
		}
		if wantKind == proto.ExecutionPoolNode {
			return firstNode
		}
		if wantKind == proto.ExecutionPoolAPI {
			return firstAPI
		}
		return cmp.Or(firstAPI, firstNode)
	}
	return proto.ExecutionPoolDefaultSlots{
		Chat:       pick(stored.Chat, proto.ExecutionPoolNode, "core", "assistant"),
		Background: pick(stored.Background, "", "api-kb", "api-inbox-triage"),
		Agent:      pick(stored.Agent, proto.ExecutionPoolNode, "dev", "core"),
	}
}

// poolSlotsUpdate is PUT /api/v1/execution/pools/slots: the slots it names, each a pool's id or alias, "" to clear
// one. A slot it leaves out keeps what it has.
type poolSlotsUpdate struct {
	Chat       *proto.ExecutionPoolID `json:"chat,omitempty"`
	Background *proto.ExecutionPoolID `json:"background,omitempty"`
	Agent      *proto.ExecutionPoolID `json:"agent,omitempty"`
}

// The model_config.* purposes each default slot stands in front of. They, not the slots, decide what runs, so a slot
// that changes writes its pool into them.
var (
	chatSlotPurposes  = []string{"assistant"}
	agentSlotPurposes = []string{"agent.new"}
	// legacyAPIPurposes are the direct-API purposes: each is synthesized as an api pool, and the background slot's.
	legacyAPIPurposes = []string{"kb", "inbox.triage", "agent.delegate", "translate"}
)

// saveExecutionPoolSlots sets the default slots in names and, for each one it changes, puts the slot's purposes on
// the new pool. A slot it names with the pool every client already shows there (GET infers one for a slot nobody set)
// is kept without touching its purposes, so a client that sends back what it was shown overwrites nothing the owner
// configured. Every record is validated as PATCH /api/v1/model-config/purposes/{id} validates it before anything is
// written, and the slots and the records are written together or not at all.
func (s *Service) saveExecutionPoolSlots(ctx context.Context, in poolSlotsUpdate) (proto.ExecutionPoolDefaultSlots, error) {
	s.models.mu.Lock()
	defer s.models.mu.Unlock()

	none := proto.ExecutionPoolDefaultSlots{}
	st := s.store()
	if st == nil {
		return none, errors.New("settings store is unavailable")
	}
	var next proto.ExecutionPoolDefaultSlots
	if _, err := st.Setting(ctx, execPoolSlotsKey, &next); err != nil {
		return none, err
	}
	effective := s.effectiveExecutionPools(ctx)
	shown := s.effectivePoolSlots(ctx, effective)
	values := map[string]any{}
	set := func(named, slot *proto.ExecutionPoolID, was proto.ExecutionPoolID, requireNode bool, purposes []string) error {
		if named == nil {
			return nil
		}
		id := strings.TrimSpace(named.String())
		if id == "" {
			*slot = ""
			return nil
		}
		ep, ok := findEffectivePool(effective, id)
		if !ok {
			return errPoolNotFound
		}
		if requireNode && ep.config.Kind != proto.ExecutionPoolNode {
			return i18n.Err("assistant-execution.err_pool_not_node", i18n.Args{"pool": ep.config.ID.String()})
		}
		*slot = ep.config.ID
		if ep.config.ID == was {
			return nil
		}
		return s.poolSlotRecords(ctx, ep.config, purposes, values)
	}
	if err := set(in.Chat, &next.Chat, shown.Chat, true, chatSlotPurposes); err != nil {
		return none, err
	}
	if err := set(in.Background, &next.Background, shown.Background, false, legacyAPIPurposes); err != nil {
		return none, err
	}
	if err := set(in.Agent, &next.Agent, shown.Agent, true, agentSlotPurposes); err != nil {
		return none, err
	}
	values[execPoolSlotsKey] = next
	if err := putSettingsTogether(ctx, st, values); err != nil {
		return none, err
	}
	return s.effectivePoolSlots(ctx, s.effectiveExecutionPools(ctx)), nil
}

// poolSlotRecords adds to values the model_config.* records that put purposes on pool p's first candidate: its
// provider, model and effort over what each purpose keeps of its own (its permission mode, the main chat's Claude
// profile). Nothing is written here. A purpose that cannot run on the pool refuses the change with the reason
// Settings › Model configuration would give; one that follows another purpose's record is left to that record.
func (s *Service) poolSlotRecords(ctx context.Context, p proto.ExecutionPoolConfig, purposes []string, values map[string]any) error {
	c0 := poolCandidates(p)[0]
	providerIDs := s.poolProviderIDs(ctx, p.Kind, c0)
	providers := s.modelProviders(ctx)
	for _, id := range purposes {
		purpose, err := s.modelPurpose(ctx, id, providers)
		if err != nil {
			return err
		}
		if modelRecordID(purpose) != id {
			continue
		}
		base, _, err := s.modelBaseline(ctx, purpose)
		if err != nil {
			return err
		}
		rec, err := s.modelRecord(ctx, id)
		if err != nil {
			return err
		}
		b := rec.Binding
		b.Model, b.Effort = strings.TrimSpace(c0.Spec.Model), strings.TrimSpace(c0.Spec.Effort)
		err = i18n.Err("assistant-models.err_provider_missing")
		for _, providerID := range providerIDs {
			b.Provider = providerID
			if err = s.validateModel(ctx, purpose, mergeModel(base, b), providers); err != nil {
				continue
			}
			// A purpose the hub calls itself is left callable (an address, a model, a key), as triageInUse holds
			// inbox.triage on its own route: a slot never trades a working purpose for one that cannot run.
			if purpose.Kind == "api" && !s.modelUsable(ctx, effectiveModel(purpose, base, b)) {
				err = i18n.Err("assistant-models.err_not_callable")
				continue
			}
			break
		}
		if err != nil {
			return err
		}
		rec.Revision, rec.Binding = rec.Revision+1, b
		values[modelRecordKey(id)] = rec
	}
	return nil
}

// poolProviderIDs are the model providers a model_config.* record can name for pool candidate c, best first: its
// launcher for a computers' pool; for an API pool the connection its channel names, then the ones the channel keeps
// that the hub can call (a direct API before a Messages gateway). validateModel picks the first a purpose takes.
func (s *Service) poolProviderIDs(ctx context.Context, kind proto.ExecutionPoolKind, c proto.ExecutionPoolCandidate) []string {
	var ids []string
	add := func(id string) {
		if id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	runtime, channel := strings.TrimSpace(c.Spec.Runtime), strings.TrimSpace(c.Spec.Channel)
	if launcher := strings.TrimSpace(c.Launcher); launcher != "" {
		return []string{launcherProvider(launcher)} // the launcher it names, and no other in its place
	}
	if kind == proto.ExecutionPoolNode {
		switch {
		case runtime != "" && channel != "":
			add(launcherProvider(s.execDecl(ctx).launcherFor(runtime, channel)))
		case channel == "":
			add(launcherProvider(runtime)) // a runtime named alone is its own plain launcher
		default:
			// The runtime is chosen per computer at dispatch: a purpose's record names one launcher, any the
			// channel keeps that the purpose takes.
			for _, a := range s.execDecl(ctx).aliases {
				if a.spec.Channel == channel {
					add(launcherProvider(a.name))
				}
			}
		}
		return ids
	}
	if strings.HasPrefix(channel, "legacy.") {
		add(channel)
		return ids
	}
	var gateways []string
	caps := s.execDecl(ctx).runtimes
	for _, l := range s.storedLaunchers(ctx) {
		if l.Name != channel && l.Channel != channel {
			continue
		}
		switch {
		case l.Kind == "api":
			add(launcherProvider(l.Name))
		case managedProtocol(l.ManagedLauncher, caps) == proto.ProtocolAnthropicMessages:
			// The hub calls a runtime's gateway as Messages (apiConfig): one whose runtime speaks another
			// protocol to it (Codex, Responses) is not one it can call.
			gateways = append(gateways, launcherProvider(l.Name))
		}
	}
	for _, id := range gateways {
		add(id)
	}
	return ids
}

func (s *Service) buildExecutionPoolView(ctx context.Context, ep effectivePool, decl execDecl) proto.ExecutionPoolView {
	ready := []string{}
	if ep.config.Kind == proto.ExecutionPoolNode {
		cands := poolCandidates(ep.config)
		for _, mID := range poolCandidateMachines(ep.config, decl, nil) {
			mr, ok := decl.machines[mID]
			if !ok || !mr.Online {
				continue
			}
			for _, c := range cands {
				v := resolvePoolCandidateVerdict(decl, c, mID, proto.ExecutionSpec{})
				if !v.blocked() {
					ready = append(ready, mID)
					break
				}
			}
		}
	}
	active := s.countPoolActiveTasks(ctx, ep.config)
	avail := -1
	if ep.config.MaxConcurrentTasks > 0 {
		avail = max(0, ep.config.MaxConcurrentTasks-active)
	}
	return proto.ExecutionPoolView{
		ExecutionPoolConfig: ep.config,
		Materialized:        ep.materialized,
		ReadyMachines:       ready,
		ActiveTasks:         active,
		AvailableSlots:      avail,
	}
}
