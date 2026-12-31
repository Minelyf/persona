package node

import (
	"cmp"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"time"

	nodeassistant "github.com/nwverse/persona/server/internal/node/assistant"
	assistantguest "github.com/nwverse/persona/server/internal/node/assistant/guest"
	"github.com/nwverse/persona/server/internal/node/nodekit"
	"github.com/nwverse/persona/server/internal/node/sessionexec/assistant"
	"github.com/nwverse/persona/server/internal/node/sessionexec/record"
	"github.com/nwverse/persona/server/internal/nodeclient"
	"github.com/nwverse/persona/server/internal/proto"
)

// The user compacting an assistant conversation (docs/assistant/assistant.md "Manual compaction"): /compact to claude, the way an idle
// one is compacted (compactIdle), or thread/compact/start to Codex. Where it is at goes in the session state
// (session.compaction): the apps show it, and one that a node restart cut off is not left running.

// takeWarmOverflowHeal atomically claims p for the warm overflow heal after the (potentially slow) whole-transcript
// scan. The entry checks read busy/compacting/taskCount once before the scan; while the JSONL is scanned the output
// reader can advance a queued message, start a turn or add a background task. Under n.mu and p.mu it re-verifies
// that p is still the conversation's registered live process and that workingLocked is false (no turn, background
// task, compaction, or delivered message Claude has not finished with), then removes it from the process map with
// the same atomic removal as takeAssistantLocked. It returns false with p left registered and running when the
// process was replaced/exited or gained work during the scan; the caller then skips the kill and keeps the ordinary
// in-place compaction path, so a message already delivered to the process is never lost to a strong kill (#24951
// review).
func (n *Node) takeWarmOverflowHeal(id string, p *nodeassistant.Process) (taken *nodeassistant.Process, claimed bool) {
	if p != nil && n.subagentUnder(p) {
		return nil, false
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if !n.processes.TakeWarmOverflowHeal(id, p) {
		return nil, false
	}
	p.KeepLaunch(&n.policy)
	n.seat().Forget(p, false) // n->k (#33387)
	return p, true
}

// assistantCompact starts compacting conversation id, resuming its process when it is not running; with onlyRunning
// (the hub compacting a meeting's room, #8253) it refuses not_running instead: a process that exited since the hub saw it
// running is never started only to be compacted.
func (n *Node) assistantCompact(ctx context.Context, id string, onlyRunning bool, origin ...string) (compactErr error) {
	if err := n.awaitStateLoaded(ctx); err != nil {
		return err
	}
	if n.runtimeAssistant(id) {
		return n.assistantCompactRuntime(ctx, id, onlyRunning, origin...)
	}
	if !validID(id) {
		return errors.New("invalid session id")
	}
	if saved, ok := n.state.Get(id); ok && proto.IsExternalLauncher(saved.Launcher()) {
		var finish func()
		ctx, finish = n.beginExternalStartup(ctx, id)
		defer finish()
	}
	defer n.assistantExec().Life().Take(id)() // not while a send or a restore has this conversation's process (model_restore.go)
	// As in admitAssistant, a start after pruning the only, refused turn counts as starting only while it can still come up.
	drop := func() {}
	defer func() {
		if compactErr != nil {
			drop()
		}
	}()
	n.mu.Lock()
	p := n.processes.Session(id)
	n.mu.Unlock()
	if err := n.checkLiveAssistantDir(nodeassistant.RefTo(p)); err != nil {
		return err
	}
	if p.CacheWarmTripped() {
		if !n.recycleTrippedCacheWarm(p) {
			return cacheWarmBusy(ctx)
		}
		p = nil
	}
	// warmOverflowHealed marks that the warm process was intentionally stopped to heal a trailing context-overflow
	// transcript; the cold-start branch below must run even when the caller asked only for a running process
	// (only_running, the hub's meeting-room compaction, #8253), because the process WAS running and is gone by design.
	warmOverflowHealed := false
	if p != nil && p.Alive() {
		scan, err := p.CheckCompact(false)
		if err != nil {
			return err
		}
		// A warm idle Claude process still holds the poisoned context-overflow turn in memory, and the transcript may
		// end on the synthetic overflow entry plus a failed local /compact tail (#24951). Stop that process with the
		// same machinery as the send-path refusal heal, forget its task inventory and snapshot watermark, and fall
		// through to the cold-start branch, which prunes the transcript and starts /compact on clean history. A
		// process with background tasks is left alone (its tasks would go with it); non-Claude agents, a session open
		// in a genuinely external Claude client and clean/other-error transcripts keep the ordinary in-place
		// compaction. The open-elsewhere check excludes this node's own warm process tree, whose sessions/<pid>.json
		// lock would otherwise self-match and silently skip the heal.
		if scan {
			ownedPIDs := []int{}
			if idn, ok := n.Assistants().Read(nodeassistant.RefTo(p)); ok && idn.PID > 0 {
				ownedPIDs = append(ownedPIDs, idn.PID)
			}
			if _, _, openElsewhere := n.claudeOpenElsewhereExcept(id, ownedPIDs...); !openElsewhere &&
				n.transcriptHasTrailingClaudeContextOverflow(id) {
				// The scan above read the whole transcript without p.mu; re-check the process state atomically
				// before the kill so a queued/delivered message or a turn that started during the scan keeps its
				// process. On a failed claim the process stays registered and the ordinary in-place /compact below
				// runs (the same rule as the task-bearing and busy guards).
				held, claimed := n.takeWarmOverflowHeal(id, p)
				if claimed {
					stopAndWait([]*nodeassistant.Process{held})
					n.clearTasks(id)
					n.mu.Lock()
					delete(n.ctxSent, id) // a fresh process takes the whole snapshot
					n.mu.Unlock()
					p = nil
					warmOverflowHealed = true
				} else {
					if _, err := p.CheckCompact(true); err != nil {
						return err
					}
					// A background task or a held queued message appeared during the scan: do not kill the
					// process; continue with in-place compaction.
				}
			}
		}
	}
	if p == nil || !p.Alive() {
		if err := nodeassistant.CheckCompactRestart(onlyRunning, warmOverflowHealed); err != nil {
			return err
		}
		if n.transcriptPath(id) == "" {
			return refusal("gone", "\u8fd9\u4e2a\u5bf9\u8bdd\u7684\u8bb0\u5f55\u5df2\u7ecf\u4e0d\u5728\u4e86", nil)
		}
		if err := n.awaitStateLoaded(ctx); err != nil {
			return err
		}
		st, _ := n.state.Get(id)
		isGuest, isRoom, guestKind, guestTools, infoCwd := n.guests(nil).Resolve(id, st.Cwd())
		if isGuest && assistant.CheckGuestToolsForKind(guestKind, guestTools) != nil {
			if isRoom {
				return assistantguest.ErrRoomRecord
			}
			return assistantguest.ErrAgent
		}
		launcher, cwd := st.Launcher(), st.Cwd()
		if isGuest {
			cwd = cmp.Or(strings.TrimSpace(cwd), strings.TrimSpace(infoCwd))
			if err := n.guestPaths(nil).CheckCwd(isRoom, cwd); err != nil {
				return err
			}
		}
		if launcher == "" {
			launcher = cmp.Or(n.conversationAgent(id), "claude")
		}
		var agentKind string
		if !proto.IsExternalLauncher(launcher) {
			if err := n.managed.Ensure(ctx, launcher, n); err != nil {
				return err
			}
			var err error
			agentKind, err = n.assistantAgent(ctx, launcher)
			if err != nil {
				return err
			}
			n.cancelAssistantRecovery(id)
			if held := n.takeAssistant(id); held != nil {
				stopAndWait([]*nodeassistant.Process{held})
			}
		}
		var err error
		// A guest (a meeting's room too) starts as on any resume: spawnClaude reads its tools and kind from its record
		// (no built-in tools, strict MCP config, project setting sources, its own settings and profile), and
		// spawnAssistant refuses one whose launcher runs another agent by now.
		resolved, current, answered := n.assistantModelDecision(ctx, id)
		visitor := !isGuest && !st.Visitor() && n.sessionFlags().Visitor(id)
		if !isGuest && current.Visitor && !st.Visitor() && !visitor {
			return nodekit.ErrVisitorMismatch
		}
		saved, requireOrigin, restrictCategories := nodeassistant.PlanColdCompact(st, current.Execution, isGuest, visitor, n.startsAsMain(id, st.IsMain(), current, answered), answered)
		if requireOrigin {
			return errAssistantOriginUnknown
		}
		if restrictCategories {
			n.failClosedUnattestedSessionCategories(id)
		}
		execution := modelExecution{Execution: saved}
		if execution.Visitor && (proto.IsExternalLauncher(launcher) || !n.cli(agentKind).isolatesVisitors()) {
			n.logf("%s", nodekit.VisitorUnisolatedLog(id, cmp.Or(agentKind, launcher)))
		}
		if proto.IsExternalLauncher(launcher) {
			if err := nodeassistant.AuthorizeExternalCompact(ctx, launcher, resolved, current.Execution, &execution.Execution); err != nil {
				return err
			}
			execution.MainCompactWindow = n.mainWindowOn(launcher, current.MainCompactWindow)
			if err := n.checkExternalAssistant(ctx, id, launcher, execution, false); err != nil {
				return err
			}
			agentKind, err = n.assistantAgent(ctx, launcher)
			if err != nil {
				return err
			}
			n.cancelAssistantRecovery(id)
			if held := n.takeAssistant(id); held != nil {
				stopAndWait([]*nodeassistant.Process{held})
			}
		} else {
			if execution.PersistedModel && execution.Model != "" {
				n.sanitizePersistedModel(ctx, id, launcher, st, &execution, false, st.IsMain() || st.FollowsSetting(), "")
			}
			if execution.Effort != "" && validModesFor(agentKind, "", execution.Effort) != nil {
				execution.Effort = ""
			}
			if !isGuest && current.MainCompactWindow > 0 {
				// An older or unavailable hub leaves the saved window in effect.
				execution.MainCompactWindow = n.cli(agentKind).compactWindow(launcher, execution.MainCompactWindow, current.MainCompactWindow)
			}
		}
		cli := n.cli(agentKind)
		if cwd, err = cli.compactDir(id, cwd, st, isGuest, isRoom); err != nil {
			return err
		}
		n.compactions().PrepareOpening(ctx, id, launcher, cwd, st, isGuest, cli.readsClaudeFile(), current.Execution, &execution.Execution)
		// A trailing refused turn is no context the compaction would summarize: it is cut, and a session left with no
		// file by that starts under the id rather than resuming nothing.
		emptied, nothingLeft := cli.mendForCompact(id)
		if emptied {
			drop = n.startsBegun.begin(id, n.startWait()) // started again right below: an empty chat meanwhile
		}
		if nothingLeft {
			// If the very first turn overflowed there is no clean history to summarize: settle the compaction as done
			// through the normal completion path and start no process that would only fail with "conversation too short"
			// (#24951). The .overflow.bak backup stays on disk.
			n.contextCompacted(id)
			n.compactions().HealedOverflow(id, origin, &n.assistantState.settledCompactions)
			return nil
		}
		if p, err = n.spawnAssistant(id, cwd, launcher, cli.goesOn(id), false, execution); err != nil {
			return err
		}
		n.compactions().SaveOpening(id, launcher, cwd, st, execution.Execution)
	}
	if proto.IsExternalLauncher(p.StartedWith().Launcher) && ctx.Err() != nil {
		return externalAdapterError(ctx, ctx.Err())
	}
	if err := n.checkLiveAssistantDir(nodeassistant.RefTo(p)); err != nil {
		return err
	}
	if err := n.compactions().Start(ctx, p, time.Now().UTC(), origin...); err != nil {
		return err
	}
	return finishExternalStartup(ctx)
}

// coldCompaction is what a CLI needs of a conversation without a process that is started only to be compacted.
type coldCompaction interface {
	// isolatesVisitors says a visitor's process is kept from the owner's files and settings.
	isolatesVisitors() bool
	// compactWindow is the main conversation's window: saved, or the one the manager names now.
	compactWindow(launcher string, saved, now int) int
	// compactDir is where conversation id starts, cwd by its record st.
	compactDir(id, cwd string, st record.View, isGuest, isRoom bool) (string, error)
	// mendForCompact cuts what no compaction can summarize from the end of the transcript. emptied: a refused turn was all
	// it had. nothingLeft: a turn that overflowed was, so there is nothing to compact.
	mendForCompact(id string) (emptied, nothingLeft bool)
	// goesOn says the CLI has a conversation id to resume.
	goesOn(id string) bool
}

func (plainCLI) isolatesVisitors() bool                   { return false }
func (plainCLI) compactWindow(_ string, saved, _ int) int { return saved }
func (c plainCLI) compactDir(_, cwd string, _ record.View, isGuest, isRoom bool) (string, error) {
	if isGuest {
		return cwd, c.n.guestPaths(nil).CheckCwd(isRoom, cwd)
	}
	if cwd == "" {
		cwd = c.n.assistantFallbackDir()
	}
	return cwd, nil
}
func (plainCLI) mendForCompact(string) (emptied, nothingLeft bool) { return false, false }
func (c plainCLI) goesOn(id string) bool                           { return c.n.transcriptPath(id) != "" }

func (claudeCLI) isolatesVisitors() bool { return true }
func (c claudeCLI) compactWindow(launcher string, _, now int) int {
	return c.n.mainWindowOn(launcher, now)
}

// The signatures of a refused turn and of a context overflow (the synthetic entry plus the failed local /compact tail) are
// distinct. With a clean turn left the start runs /compact on the repaired history.
func (c claudeCLI) mendForCompact(id string) (emptied, nothingLeft bool) {
	if pruned, clean := c.n.healClaudeRefusalTranscript(id); pruned && !clean {
		return true, false // no file is left to look for the other in
	}
	pruned, clean := c.n.healClaudeContextOverflowTranscript(id)
	return false, pruned && !clean
}

func (c codexCLI) compactDir(id, _ string, st record.View, _, _ bool) (string, error) {
	return c.n.codexAssistantResumeDir(id, st)
}
func (codexCLI) goesOn(string) bool { return true } // its app-server finds the thread, or refuses

func (n *Node) startsAsMain(id string, stored bool, current modelExecution, answered bool) bool {
	main, forget := nodeassistant.CompactStartsAsMain(stored, current.IsMain, current.OriginKnown, answered, n.policy.HasLaunch(id))
	if forget {
		n.writes().Forget(id, n.policyRecords())
	}
	return main
}

func (n *Node) compactions() nodeassistant.Compactions {
	return nodeassistant.NewCompactions(n.state, n.cacheWarmPool(), n, switchConnection{n}, n.logger)
}

// Resolve local transcript paths through their respective scope and runtime owners.
func (n *Node) handoffReference(id string) (string, string) {
	id = n.resolveSessionAlias("assistant.handoff", id)
	native := id
	var path string
	if conv := n.agyHandoffConversation(id); conv != "" {
		native = conv
		if localAgyCompactionRuntime(n.runtimes.ownerOf(id)) {
			if file := n.agyTranscriptFilePath(conv); n.scopedTranscriptAllows(file) {
				path = file
			}
		}
	} else {
		if source, ok := n.codexSource(id); ok && source.thread != "" {
			native = source.thread
		} else if alias := n.runtimes.TranscriptOf(id); alias != "" {
			native = alias
		} else if runtimeSessionID(id) {
			if thread := n.runtimeCodexThreadOf(id); thread != "" {
				native, id = thread, thread
			}
		}
		if nodeclient.ValidSessionID(native) || runtimeSessionID(id) {
			path = n.transcriptPath(id)
		}
	}
	return nodeassistant.HandoffReference(native, path)
}

func (n *Node) assistantHandoff(ctx context.Context, id string, skipBackground bool) (assistant.Handoff, error) {
	if !n.runtimeAssistant(id) {
		if !nodeclient.ValidSessionID(id) {
			return assistant.Handoff{}, errors.New("invalid session id")
		}
		return nodeassistant.FileHandoff(n, id, n.transcriptPath(id), skipBackground)
	}
	ctx, cancel := context.WithTimeout(ctx, runtimeCallTimeout)
	defer cancel()
	host, err := n.runtimeFor(ctx, "session.items", id)
	if err != nil {
		return assistant.Handoff{}, err
	}
	if host == nil {
		return assistant.Handoff{}, refusal("gone", "The runtime conversation history is unavailable.", nil)
	}
	var page struct {
		Items []proto.Item `json:"items"`
	}
	args := struct {
		SessionID string `json:"session_id"`
		Limit     int    `json:"limit"`
	}{id, nodeassistant.HandoffPageLimit}
	if err := host.peer.Call(ctx, "session.items", args, &page); err != nil {
		return assistant.Handoff{}, err
	}
	var history nodeassistant.CompactHistory
	if conv, ok := strings.CutPrefix(id, agyAgent+"-"); ok && localAgyCompactionRuntime(host) && nodeclient.ValidSessionID(conv) {
		dir := n.agyRootFor(conv)
		if root, err := agyBrain(dir, conv); err == nil {
			defer root.Close()
			if h, _, err := n.agyRead(root, filepath.Join(dir, conv), conv, nil); err == nil {
				history = h
			}
		}
	}
	return nodeassistant.RuntimeHandoff(page.Items, history, skipBackground), nil
}

// CompactInstructions prefers an explicit manager answer, including an empty override.
func (n *Node) CompactInstructions(id string) string {
	if n.peer != nil {
		if p := n.assistantContext(id).CompactInstructions; p != nil {
			return *p
		}
	}
	st, _ := n.state.Get(id)
	return st.CompactInstructions()
}
