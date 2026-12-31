package node

import (
	"cmp"
	"context"
	"errors"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/node/agentexec"
	"github.com/nwverse/persona/server/internal/node/agentexec/agy"
	"github.com/nwverse/persona/server/internal/node/agentexec/runtimereg"
	nodeassistant "github.com/nwverse/persona/server/internal/node/assistant"
	assistantguest "github.com/nwverse/persona/server/internal/node/assistant/guest"
	"github.com/nwverse/persona/server/internal/node/localext"
	"github.com/nwverse/persona/server/internal/node/nodekit"
	sessionassistant "github.com/nwverse/persona/server/internal/node/sessionexec/assistant"
	"github.com/nwverse/persona/server/internal/node/sessionexec/record"
	"github.com/nwverse/persona/server/internal/proto"
)

func (n *Node) assistantCompactRuntime(ctx context.Context, id string, onlyRunning bool, origin ...string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	defer n.execution().Writes().Take(id)()
	if err := ctx.Err(); err != nil {
		return err
	}
	callCtx, cancel := context.WithTimeout(ctx, runtimeCallTimeout)
	defer cancel()
	host, label, _ := n.runtimes.belongs(id)
	if host == nil && !onlyRunning {
		var err error
		host, err = n.runtimeFor(callCtx, "session.send", id)
		if err != nil {
			return err
		}
		if err := callCtx.Err(); err != nil {
			return err
		}
		if host == nil {
			if label == "" {
				label, _, _ = strings.Cut(id, "-")
			}
			return n.runtimeAway(ctx, label)
		}
	}
	if !onlyRunning && nodeassistant.Automatic(origin) {
		if cli, ok := n.cli(host.agent()).(runtimeCompacter); ok {
			return cli.autoCompact(ctx, host, id)
		}
	}
	_, err := n.startRuntimeCompactionLocked(ctx, host, id, true, false, onlyRunning)
	return err
}

// runtimeCompacter is a CLI whose companion compacts on an account it shares with others and tells more of it.
type runtimeCompacter interface {
	autoCompact(ctx context.Context, h *runtimeConn, id string) error
	// compactChannel is the account conversation id runs on through launcher.
	compactChannel(ctx context.Context, h *runtimeConn, id, launcher string) (*agyChannelSpec, error)
	// compactBegun and compactSent are said around the request; stopped: the list showed the conversation as stopped.
	compactBegun(id string, assistant bool)
	compactSent(id string, at time.Time) (stopped bool)
}

func (c agyCLI) compactChannel(ctx context.Context, h *runtimeConn, id, launcher string) (*agyChannelSpec, error) {
	return c.n.agyChannelForRuntime(c.n.withSessionAgySource(ctx, id), h, launcher)
}
func (c agyCLI) compactBegun(id string, assistant bool) {
	c.n.prewarmMCPDiscovery(id, assistant, localext.AgyPrewarmQuery(id, assistant))
}
func (c agyCLI) compactSent(id string, at time.Time) bool { return c.n.clearAgyStopped(id, at) }

// The manager decides when the main conversation and direction leads are due.
// Share the account gate with silent compacts. A busy refusal lets queued
// messages through immediately.
func (c agyCLI) autoCompact(ctx context.Context, host *runtimeConn, id string) error {
	n := c.n
	if err := n.awaitStateLoaded(ctx); err != nil {
		return err
	}
	if n.runtimes.activeCompaction(id) != nil {
		return nodeassistant.RuntimeCompactingRefusal(ctx)
	}
	busy := func() error {
		return refusal("busy", i18n.T(i18n.From(ctx), "assistant-conversation_segments.busy"), nil)
	}
	row, ok := host.row(id)
	if !ok || row.Starting || (row.Status != proto.StatusIdle && row.Status != proto.StatusDone) || !n.runtimes.ownsLive(host, id) {
		return busy()
	}
	permit, ok := n.agyQuota.Reserve(agyIdleQuotaScope(host, row), n.agyNow())
	if !ok {
		return busy()
	}
	finish := func(err error) {
		live := n.runtimes.ownsLive(host, id)
		n.agyQuota.Finish(permit, id, n.agyNow(), live && err == nil, live && agy.QuotaFailure(err))
	}
	if !n.runtimes.ownsLive(host, id) {
		n.agyQuota.Finish(permit, id, n.agyNow(), false, false)
		return busy()
	}
	// Visible compactions settle at the first checkpoint. A probe uses the
	// silent protocol so a checkpoint admits input without releasing the account.
	started, err := n.startRuntimeCompactionLocked(ctx, host, id, true, permit.IsProbe(), false)
	if err != nil {
		finish(err)
		return err
	}
	go func() {
		finish(started.Wait())
	}()
	return nil
}

func (n *Node) startRuntimeCompactionLocked(ctx context.Context, host *runtimeConn, id string, isAssistant, silent, onlyRunning bool) (*nodeassistant.RuntimeCompact, error) {
	n.forgetCacheWarm(id)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := n.awaitStateLoaded(ctx); err != nil {
		return nil, err
	}
	var st record.View
	if n.state != nil {
		st, _ = n.state.Get(id)
	}
	var roGen, roCapGen uint64
	roEnforce := false
	var err error
	if host != nil {
		roGen, roCapGen = host.currentProfileGen(), host.currentCapGen()
		roEnforce, err = n.readonlyActionGate(ctx, host, id, roGen, roCapGen, false, false, nil, st.Launcher(), false)
		if err != nil {
			return nil, err
		}
	}
	isGuest, isRoom, guestKind, guestTools, resolvedCwd := n.guests(nil).Resolve(id, "")
	if isGuest {
		if host != nil && !n.runtimeSupportsGuest(host) {
			return nil, assistantguest.ErrAgent
		}
		if err := n.guestPaths(nil).ValidateRuntimePolicy(isRoom, guestKind, guestTools, resolvedCwd); err != nil {
			return nil, err
		}
		guestKind = sessionassistant.GuestRuntimeKind(guestKind)
	}
	var cwd string
	if isGuest {
		cwd = resolvedCwd
	} else {
		cwd = n.runtimeAssistantCwd(id, "", st)
	}
	visitor := !isGuest && n.sessionFlags().Visitor(id)
	scope := nodeassistant.CompactScope(st, isAssistant, isGuest, visitor, visitor && host != nil && n.runtimeSupportsGuest(host), n.assistantOrigin(id) == originInbox)
	isolate, inbox, main := scope.Attestation()
	assistant, allowOwner := scope.Environment()
	if visitor && isolate {
		guestKind = sessionassistant.GuestVisitor
		guestTools = assistantguest.VisitorRuntimeTools(n.discoverMCP, ctx, id, true)
	} else if visitor {
		n.logf("%s", nodekit.VisitorUnisolatedLog(id, cmp.Or(host.agent(), st.Launcher(), "runtime")))
	}
	if inbox && host != nil && !n.runtimeSupportsInbox(host) {
		return nil, refusal(proto.CodeLauncherIncompatible, i18n.T(i18n.From(ctx), "rpc-errors.inbox_launcher_unsupported"), map[string]any{"retryable": false, "reason": "inbox_launcher_unsupported"})
	}
	var agyChannel *agyChannelSpec
	var own runtimeCompacter
	if host != nil {
		own, _ = n.cli(host.agent()).(runtimeCompacter)
	}
	if own != nil && st.Launcher() != "" {
		if agyChannel, err = own.compactChannel(ctx, host, id, st.Launcher()); err != nil {
			return nil, err
		}
	}
	writeProfile, err := n.writes().Runtime(ctx, host.writeSupport(), cwd, main, n.knownAgyDirs)
	if err != nil {
		return nil, err
	}
	callCtx, cancel := context.WithTimeout(ctx, runtimeSendCallTimeout(host))
	defer cancel()
	compaction, err := n.runtimes.beginCompaction(ctx, host, id, silent, onlyRunning)
	if err != nil {
		return nil, err
	}
	if own != nil && id != "" && allowOwner {
		own.compactBegun(id, assistant)
	}
	var agyCompaction *agyCompactionCursor
	localAgy := localAgyCompactionRuntime(host)
	if assistant && allowOwner && localAgy {
		agyCompaction = n.observeAgyCompactionsLocked(host, id, false)
		defer n.observeAgyCompactionsLocked(host, id, false)
	}
	n.publishSessionsSoon()
	var instructions string
	if assistant && allowOwner {
		instructions = n.CompactInstructions(id)
	}
	var env map[string]string
	if !allowOwner {
		env = n.guestEnvForRuntime(host)
	} else if assistant {
		env = n.assistantEnvForRuntime(host, cwd, id)
	}
	req := compaction.Request(scope, cwd, localAgy, instructions, env)
	if main && host != nil && host.writeSupport().Confines() {
		req.Writes = agentexec.NewWriteBoundary(writeProfile.ForRuntime(host.writeSupport().Profiles()))
	}
	req.Channel = agyChannel
	if roEnforce && host != nil {
		req.Mode = proto.ModeDefault
		if _, gateErr := n.readonlySendGate(ctx, host, id, roGen, roCapGen, true, false, &req, st.Launcher(), false); gateErr != nil {
			n.finishRuntimeCompaction(host, id, compaction, gateErr)
			return nil, gateErr
		}
	}
	var compactPendingOrigin *runtimereg.PendingToken[*runtimeConn]
	if inbox {
		compactToken := randHex(16)
		compactPendingOrigin = n.runtimes.beginOriginStart(host, compactToken, originInbox, st.Launcher(), cwd, id)
		defer func() {
			if compactPendingOrigin != nil {
				n.runtimes.abortOriginStart(compactPendingOrigin)
			}
		}()
		req.Origin, req.OriginToken, req.InboxPolicy = new(originInbox), compactToken, n.inboxRuntimePolicy(cwd).ForRuntime()
	}
	var compactPendingGuest *runtimereg.PendingToken[*runtimeConn]
	if isolate {
		compactRoomID := ""
		if isGuest {
			compactRoomID = st.GuestRoomID()
		}
		compactPendingGuest, req.Guest = n.beginGuestIsolation(host, guestKind, guestTools, st.Launcher(), cwd, compactRoomID, id)
		defer func() {
			if compactPendingGuest != nil {
				n.runtimes.abortGuestStart(compactPendingGuest)
			}
		}()
	}
	sentAt := time.Now()
	if host != nil {
		if _, lateErr := n.readonlyActionGate(ctx, host, id, roGen, roCapGen, roEnforce, true, nil, st.Launcher(), false); lateErr != nil {
			n.finishRuntimeCompaction(host, id, compaction, lateErr)
			return nil, lateErr
		}
	}
	finishAgy := n.runtimes.agyWorkBegin(host, "session.send", id)
	reply, err := host.sender().Send(callCtx, agentexec.SessionBinding(id), req)
	guestEscalated, err := scope.SendResult(reply, err)
	finishAgy(err, false)
	if compactPendingOrigin != nil {
		n.runtimes.releaseOriginStartRecForCall(compactPendingOrigin, reply.Queued(), err)
		compactPendingOrigin = nil
	}
	if compactPendingGuest != nil && (err == nil || (errors.Is(err, context.DeadlineExceeded) && !guestEscalated)) {
		n.runtimes.releaseGuestStartRecForCall(compactPendingGuest, reply.Queued(), err)
		compactPendingGuest = nil
	}
	if err != nil {
		if isGuest {
			if attestedID, ok := n.runtimes.AbortGuestStartIfUnattested(compactPendingGuest); ok && attestedID != "" {
				if guestEscalated {
					n.state.RevokeGuest(attestedID, guestKind, "")
				}
				n.closeUnattestedRuntimeSession(ctx, host, attestedID)
			} else if guestEscalated {
				n.state.RevokeGuest(id, guestKind, "")
				n.closeUnattestedRuntimeSession(ctx, host, id)
			}
		}
		n.logRuntimeSendErr(host, "session.send", id, err)
		n.finishRuntimeCompaction(host, id, compaction, err)
		return nil, err
	}
	if own != nil && own.compactSent(id, sentAt) {
		n.publishSessionsSoon()
	}
	if assistant && !isGuest {
		n.explicitRuntimeContextCompacted(id, agyCompaction)
	}
	if reply.Queued() {
		queued := nodeassistant.QueuedCompaction()
		n.finishRuntimeCompaction(host, id, compaction, errors.New(queued.Message))
		return nil, queued
	}
	lang := i18n.From(ctx)
	go func() {
		n.finishRuntimeCompaction(host, id, compaction, compaction.AwaitSettlement(host.peer.Done(), lang))
	}()
	return compaction, nil
}

func (b *runtimeRegistry) activeCompaction(id string) *nodeassistant.RuntimeCompact {
	if b == nil || id == "" {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.compactions.Active(id)
}

func (b *runtimeRegistry) beginCompaction(ctx context.Context, host *runtimeConn, id string, silent, onlyRunning bool) (*nodeassistant.RuntimeCompact, error) {
	var generation string
	if onlyRunning {
		generation = randHex(16)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	var row proto.Session
	if host != nil {
		row, _ = host.row(id)
	}
	return b.compactions.Begin(ctx, host, id, row, b.owner[id] == host, silent, generation)
}

func (b *runtimeRegistry) compactionCheckpoint(h *runtimeConn, id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.compactions.Checkpoint(h, id)
}

func (b *runtimeRegistry) settleGeneration(h *runtimeConn, id, failure, generation string, checkpoint bool) bool {
	if b == nil || h == nil || id == "" {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.compactions.Notify(h, id, failure, generation, checkpoint)
}

func (n *Node) finishRuntimeCompaction(host *runtimeConn, id string, c *nodeassistant.RuntimeCompact, err error) {
	b := n.runtimes
	b.mu.Lock()
	var row proto.Session
	var found bool
	if c.Silent() && host != nil {
		row, found = host.row(id)
	}
	_, known := b.known[id]
	b.compactions.Finish(id, c, row, found, known, err)
	b.mu.Unlock()
	n.publishSessionsSoon()
}
