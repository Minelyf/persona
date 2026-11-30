package node

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/channel"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
)

func init() { nodeRPC(assistantwire.DeviceChannelStart, (*Node).startChannelTurn) }

func (n *Node) startChannelTurn(ctx context.Context, req assistantwire.ChannelStartRequest) (any, error) {
	return n.channelStarts.call(ctx, req, func(ctx context.Context, payload assistantwire.ChannelStartPayload) (any, error) {
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		return n.handleMethod(ctx, assistantwire.DeviceAssistantSend, raw)
	})
}

// A channel starts through a dedicated method so an older node cannot silently
// ignore a replay guard. Each epoch admits one start ID for the lifetime of its
// replay window. An expired epoch or a node restart refuses the original start.
// The book retains the actual session returned by the node, never a prompt.
type channelStartBook struct {
	mu       sync.Mutex
	leases   map[string]*channelStartLease
	expiring []*channelStartLease
}

type channelStartLease struct {
	epoch   string
	until   time.Time
	id      assistantwire.ChannelStartID
	receipt *channelStartReceipt
}

type channelStartReceipt struct {
	done   chan struct{}
	result any
	err    error
}

func (b *channelStartBook) call(ctx context.Context, req assistantwire.ChannelStartRequest, start func(context.Context, assistantwire.ChannelStartPayload) (any, error)) (any, error) {
	b.mu.Lock()
	now := time.Now()
	b.prune(now)
	if req.ID == "" && req.Epoch == "" && req.Params == nil {
		lease := &channelStartLease{epoch: newUUID(), until: now.Add(channel.QueuedMost)}
		if b.leases == nil {
			b.leases = make(map[string]*channelStartLease)
		}
		b.leases[lease.epoch] = lease
		b.expiring = append(b.expiring, lease)
		b.mu.Unlock()
		return assistantwire.ChannelStartResult{Epoch: lease.epoch}, nil
	}
	lease := b.leases[req.Epoch]
	if lease == nil || (lease.id != "" && lease.id != req.ID) {
		b.mu.Unlock()
		return nil, &rpc.Error{Code: assistantwire.CodeChannelStartEpoch, Message: "the channel start's replay window is no longer valid"}
	}
	if !validID(string(req.ID)) {
		b.mu.Unlock()
		return nil, errors.New("invalid channel start id")
	}
	if prior := lease.receipt; prior != nil {
		b.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-prior.done:
			return prior.result, prior.err
		}
	}
	if req.Params == nil || req.Params.SessionID != "" {
		b.mu.Unlock()
		return nil, errors.New("a channel start requires a new conversation")
	}
	receipt := &channelStartReceipt{done: make(chan struct{})}
	lease.id, lease.receipt = req.ID, receipt
	b.mu.Unlock()

	// Losing the manager's connection should not throw away the node's answer.
	attempt, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
	defer cancel()
	receipt.result, receipt.err = start(attempt, *req.Params)
	b.mu.Lock()
	var refusal *rpc.Error
	if receipt.err != nil && (receipt.err.Error() == assistantwire.ConfigDirClaudeOnly ||
		errors.As(receipt.err, &refusal) && refusal.Code == proto.CodeNodeOutdated) {
		lease.receipt = nil // startOn can retry these preflight refusals without a profile
	}
	close(receipt.done)
	b.mu.Unlock()
	return receipt.result, receipt.err
}

func (b *channelStartBook) prune(now time.Time) {
	// Leases share a lifetime and are minted under the lock, in expiry order.
	for len(b.expiring) > 0 && !now.Before(b.expiring[0].until) {
		delete(b.leases, b.expiring[0].epoch)
		b.expiring[0] = nil
		b.expiring = b.expiring[1:]
	}
	if len(b.expiring) == 0 {
		b.leases, b.expiring = nil, nil
	}
}
