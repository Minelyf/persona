package assistant

import (
	"context"
	"errors"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/node/agentexec"
	"github.com/nwverse/persona/server/internal/node/compactbeforeinput"
	"github.com/nwverse/persona/server/internal/node/nodekit"
	"github.com/nwverse/persona/server/internal/node/sessionexec/record"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
)

// RuntimeCompactions is updated together with the runtime registry's ownership
// and session rows. H is the connection's identity, never a source of calls.
// The caller serializes these transitions with registry updates. Waiting for
// the peer and reading the terminal result happen outside that section.
type RuntimeCompactions[H comparable] struct {
	entries map[string]runtimeEntry[H]
}

type runtimeEntry[H comparable] struct {
	host H
	run  *RuntimeCompact
}

// RuntimeCompact belongs to one send. A checkpoint can unblock ordinary
// input before the final outcome releases the maintenance slot.
type RuntimeCompact struct {
	generation       string // for idle-only sends, only the matching companion result can settle the prompt
	state            *proto.Compaction
	prevStatus       string
	prevLastText     string
	prevUpdatedAt    time.Time
	settledUpdatedAt time.Time
	settledRev       int64
	awaitingFinalRow bool
	postCompactWork  bool
	silent           bool
	proof            *compactbeforeinput.RuntimeSettlement
	checkpoint       chan struct{}
	done             chan struct{}

	failure error
}

func (c *RuntimeCompact) Done() <-chan struct{}       { return c.done }
func (c *RuntimeCompact) Checkpoint() <-chan struct{} { return c.checkpoint }
func (c *RuntimeCompact) Silent() bool                { return c.silent }
func (c *RuntimeCompact) Generation() string          { return c.generation }

func (c *RuntimeCompact) Wait() error {
	<-c.done
	return c.failure
}

func (c *RuntimeCompact) AwaitSettlement(disconnected <-chan struct{}, lang i18n.Lang) error {
	return c.proof.Await(disconnected, CompactTimeout, lang)
}

func (b *RuntimeCompactions[H]) Active(id string) *RuntimeCompact {
	c := b.entries[id].run
	if c != nil && c.state.Running() {
		return c
	}
	return nil
}

func (b *RuntimeCompactions[H]) ForgetSettled(id string) {
	if b.Active(id) == nil {
		delete(b.entries, id)
	}
}

func RuntimeCompactingRefusal(ctx context.Context) error {
	return Refusal(assistantwire.CodeConversationCompacting, i18n.T(i18n.From(ctx), "assistant-start.compacting"), "")
}

// Begin checks the very row whose activity the settlement proof will observe.
// Only a send limited to an already running companion carries a generation.
func (b *RuntimeCompactions[H]) Begin(ctx context.Context, host H, id string, row proto.Session, owned, silent bool, generation string) (*RuntimeCompact, error) {
	if b.Active(id) != nil {
		return nil, RuntimeCompactingRefusal(ctx)
	}
	if row.Starting || row.Status == proto.StatusWorking || row.Status == proto.StatusBlocked {
		return nil, queueRefusal("busy", "Wait for the current turn to finish before compacting.", nil)
	}
	// A silent, running-only request requires the loaded worker's explicit proof.
	if generation != "" && (!silent || row.Capabilities == nil || !row.Capabilities.IdleCompactIfFull || !owned) {
		return nil, queueRefusal("not_running", "The runtime cannot confirm this conversation is already running.", nil)
	}
	prevStatus := row.Status
	if prevStatus != proto.StatusIdle && prevStatus != proto.StatusDone {
		prevStatus = ""
	}
	compaction := &RuntimeCompact{
		generation: generation, prevStatus: prevStatus, prevUpdatedAt: row.UpdatedAt, silent: silent,
		done:  make(chan struct{}),
		state: &proto.Compaction{State: proto.CompactionRunning, StartedAt: time.Now().UTC()},
	}
	compaction.proof = compactbeforeinput.NewRuntimeSettlement(row, silent, compaction.generation)
	if silent {
		compaction.prevLastText = row.LastText
		compaction.checkpoint = make(chan struct{})
	}

	if b.entries == nil {
		b.entries = make(map[string]runtimeEntry[H])
	}
	b.entries[id] = runtimeEntry[H]{host, compaction}
	return compaction, nil
}

func (b *RuntimeCompactions[H]) Checkpoint(host H, id string) {
	c := b.Active(id)
	if c == nil || b.entries[id].host != host || c.checkpoint == nil {
		return
	}
	select {
	case <-c.checkpoint:
	default:
		close(c.checkpoint)
	}
}

func (b *RuntimeCompactions[H]) Notify(host H, id, failure, generation string, checkpoint bool) bool {
	c := b.Active(id)
	return c != nil && b.entries[id].host == host && c.proof.Notify(generation, failure, checkpoint)
}

func (b *RuntimeCompactions[H]) Closed(host H, id string) {
	if c := b.Active(id); c != nil && b.entries[id].host == host && c.generation != "" {
		c.proof.Settle("the session closed during compaction", "")
	}
}

func (b *RuntimeCompactions[H]) Observe(h H, s proto.Session) {
	if compact := b.entries[s.SessionID].run; compact != nil {
		if compact.state.Running() && b.entries[s.SessionID].host == h {
			compact.proof.Observe(s)
		} else if compact.silent &&
			(compact.state.State == proto.CompactionDone || compact.state.State == proto.CompactionFailed) &&
			!s.Compaction.Running() && !compact.postCompactWork {
			if s.Status == proto.StatusWorking || s.Status == proto.StatusBlocked {
				compact.postCompactWork = true
			} else if compact.awaitingFinalRow {
				// Settlement may precede the final export by several revisions. Capture it
				// on receipt, even if a later turn arrives before the list is read.
				compact.awaitingFinalRow = false
				if finished := compact.state.FinishedAt; finished != nil && !s.UpdatedAt.After(finished.Add(5*time.Second)) {
					compact.settledRev, compact.settledUpdatedAt = s.Rev, s.UpdatedAt
				}
			}
		}
	}
}

// Project hides silent maintenance until the first real work after it.
func (b *RuntimeCompactions[H]) Project(row *proto.Session) {
	if compact := b.entries[row.SessionID].run; compact != nil {
		// The settlement notification can arrive before the list replaces its working row.
		// Keep the companion's classification of that row until it reports the next one.
		if compact.state.Running() || !row.Compaction.Running() {
			row.Compaction = compact.state
		}
		if compact.silent && !compact.postCompactWork {
			if row.Compaction.Running() {
				if row.Status == proto.StatusWorking && compact.prevStatus != "" {
					row.Status = compact.prevStatus
				}
			} else if row.Status == proto.StatusWorking || row.Status == proto.StatusBlocked {
				compact.postCompactWork = true
			} else {
				withinGrace := compact.state.FinishedAt != nil && !row.UpdatedAt.After(compact.state.FinishedAt.Add(5*time.Second))
				sameRev := compact.settledRev == 0 || row.Rev <= compact.settledRev
				sameTime := !compact.settledUpdatedAt.IsZero() && !row.UpdatedAt.After(compact.settledUpdatedAt)
				compact.postCompactWork = !(sameRev && (sameTime || withinGrace) || withinGrace && row.Rev <= compact.settledRev+1)
			}
			if !compact.postCompactWork {
				row.LastText = compact.prevLastText
				if !compact.prevUpdatedAt.IsZero() {
					row.UpdatedAt = compact.prevUpdatedAt
				}
			}
		}
	}
}

// Finish publishes a new snapshot before waking waiters. The running snapshot
// may already be visible in a session list and must remain immutable.
func (b *RuntimeCompactions[H]) Finish(id string, c *RuntimeCompact, row proto.Session, found, known bool, failure error) {
	if b.Active(id) != c {
		return
	}
	if c.silent && found {
		c.settledUpdatedAt = row.UpdatedAt
		c.settledRev = row.Rev
		c.awaitingFinalRow = row.Compaction.Running()
	}
	finished := *c.state
	now := time.Now().UTC()
	finished.FinishedAt = &now
	finished.State = proto.CompactionDone
	if failure != nil {
		finished.State, finished.Error = proto.CompactionFailed, failure.Error()
	}
	c.state = &finished
	c.failure = failure
	if known {
		b.entries[id] = runtimeEntry[H]{run: c}
	} else {
		delete(b.entries, id)
	}
	close(c.done)
}

// RuntimeScope separates access to the owner's prompt and environment from
// the companion's ability to attest guest isolation. An unisolated visitor
// must still run without any owner data.
type RuntimeScope struct {
	isolate, noOwnerData, inbox, main, assistant bool
}

func CompactScope(st record.View, assistant, guest, visitor, canIsolate, inbox bool) RuntimeScope {
	restricted := guest || visitor
	inbox = inbox && !restricted
	return RuntimeScope{
		isolate:     guest || visitor && canIsolate,
		noOwnerData: restricted,
		inbox:       inbox,
		main:        assistant && st.IsMain() && !restricted && !inbox,
		assistant:   assistant || inbox,
	}
}

// Attestation determines which runtime credentials and write profile to request.
func (s RuntimeScope) Attestation() (guest, inbox, main bool) {
	return s.isolate, s.inbox, s.main
}

// Environment separates the request identity from its right to use owner data.
func (s RuntimeScope) Environment() (assistant, allowOwner bool) {
	return s.assistant, !s.noOwnerData
}

// Request uses only the environment selected for this identity. A guest
// command never includes instructions read from the owner's session.
func (c *RuntimeCompact) Request(scope RuntimeScope, cwd string, local bool, instructions string, env map[string]string) agentexec.SendRequest {
	req := agentexec.SendRequest{SilentCompaction: c.silent, Compaction: c.generation, Reading: agentexec.ReadCompaction, Assistant: scope.noOwnerData || scope.assistant, Env: env}
	if scope.noOwnerData {
		req.Mode = proto.ModeDefault
	}
	if scope.noOwnerData || !scope.assistant {
		instructions = ""
	}
	req.Text, req.CompactOnly = nodekit.CompactText(W122CompactCommand(instructions), cwd, local)
	return req
}

func (s RuntimeScope) SendResult(reply agentexec.SendAnswer, err error) (escalated bool, failure error) {
	if err == nil && s.isolate && reply.PermissionMode != "" && reply.PermissionMode != proto.ModeDefault {
		return true, errors.New("guest runtime compaction escalated permission mode")
	}
	return false, err
}

// A queued acknowledgment has no settleable generation. Record the failure
// and report the original coded refusal to the caller.
func QueuedCompaction() *rpc.Error {
	return &rpc.Error{Code: "compaction_queued", Message: "Compaction was queued, so its completion could not be tracked."}
}
