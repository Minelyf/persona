package assistant

import (
	"context"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/node/compactbeforeinput"
	"github.com/nwverse/persona/server/internal/node/sessionexec/record"
	"github.com/nwverse/persona/server/internal/proto"
)

type idleCompactionInputKey struct{}

type idleCompactionInput struct {
	at     time.Time
	policy *assistantwire.IdleCompaction
	source *proto.MessageSource
}

// WithIdleReceipt records arrival before waiting for the life lease. BeforeInput
// uses the same timestamp if this delivery creates the session record.
func WithIdleReceipt(ctx context.Context, rows *record.Store, id string, policy *assistantwire.IdleCompaction, source *proto.MessageSource) context.Context {
	in := idleCompactionInput{time.Now(), policy, source}
	rows.NoteIdleCompactionInput(id, in.at, policy, source == nil)
	return context.WithValue(ctx, idleCompactionInputKey{}, in)
}

// BeforeInput runs under the conversation life lease. A successful explicit
// compaction satisfies the idle gate for this message as well.
func (c Compactions) BeforeInput(ctx context.Context, p *Process, text string, images []proto.Image, wait time.Duration, usage func(string) (int, int)) error {
	g := &compactGate{Compactions: c, p: p, wait: wait, usage: usage}
	done, err := compactbeforeinput.RunExplicit(ctx, g, compactbeforeinput.NewRequest(p.ID(), text, images))
	if err != nil || done {
		return err
	}
	input, ok := ctx.Value(idleCompactionInputKey{}).(idleCompactionInput)
	if !ok {
		return nil
	}
	c.records.NoteIdleCompactionInput(p.ID(), input.at, input.policy, input.source == nil)
	return compactbeforeinput.RunIdle(ctx, g, c.records, p.ID(), compactbeforeinput.NewIdleInput(input.policy, input.source))
}

type compactGate struct {
	Compactions
	p     *Process
	wait  time.Duration
	usage func(string) (int, int)
}

func (g *compactGate) View() compactbeforeinput.View {
	return g.p.CompactionView()
}

func (g *compactGate) Compacting() bool {
	_, compacting, _, _ := g.p.Activity()
	return compacting
}

func (g *compactGate) Exited() <-chan struct{} { return g.p.Exited() }
func (g *compactGate) Logf(format string, args ...any) {
	if g.logger != nil {
		g.logger.Printf(format, args...)
	}
}
func (g *compactGate) ShortID(id string) string         { return shortID(id) }
func (g *compactGate) ContextUse(id string) (int, int)  { return g.usage(id) }
func (g *compactGate) CompactionTimeout() time.Duration { return CompactTimeout }
func (g *compactGate) IdleWait() time.Duration          { return g.wait }
func (g *compactGate) StartCompaction(ctx context.Context, at time.Time, origin string) error {
	return g.Start(ctx, g.p, at, origin)
}
func (g *compactGate) Refusal(code, message string, data map[string]any) error {
	return queueRefusal(code, message, data)
}
func (g *compactGate) CompactionOf(id string) *proto.Compaction {
	st, _ := g.records.Get(id)
	return st.Compaction()
}
