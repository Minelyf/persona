package node

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/channel"
	"github.com/nwverse/persona/server/internal/rpc"
)

func TestPluginChannelStartReceiptSurvivesLostManagerReply(t *testing.T) {
	var book channelStartBook
	var starts atomic.Int32
	started, finish := make(chan struct{}), make(chan struct{})
	start := func(ctx context.Context, _ assistantwire.ChannelStartPayload) (any, error) {
		starts.Add(1)
		close(started)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-finish:
			return "runtime-assigned-session", nil
		}
	}
	probe, err := book.call(t.Context(), assistantwire.ChannelStartRequest{}, start)
	if err != nil {
		t.Fatal(err)
	}
	request := assistantwire.ChannelStartRequest{
		Epoch:  probe.(assistantwire.ChannelStartResult).Epoch,
		ID:     assistantwire.ChannelStartID(newUUID()),
		Params: &assistantwire.ChannelStartPayload{Text: "first message"},
	}
	ctx, disconnect := context.WithCancel(t.Context())
	defer disconnect()
	old := make(chan error, 1)
	go func() {
		_, err := book.call(ctx, request, start)
		old <- err
	}()
	<-started
	disconnect()
	close(finish)
	got, err := book.call(t.Context(), request, start)
	if err != nil || got != "runtime-assigned-session" || starts.Load() != 1 {
		t.Fatalf("replayed result = %v, calls = %d, error = %v", got, starts.Load(), err)
	}
	if err := <-old; err != nil {
		t.Fatal(err)
	}
	var replacement channelStartBook
	_, err = replacement.call(t.Context(), request, start)
	var re *rpc.Error
	if !errors.As(err, &re) || re.Code != assistantwire.CodeChannelStartEpoch || starts.Load() != 1 {
		t.Fatalf("another node epoch accepted a stale start: %v", err)
	}
}

func TestPluginChannelStartReceiptExpiryFencesDelayedReplay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var book channelStartBook
		starts := 0
		start := func(context.Context, assistantwire.ChannelStartPayload) (any, error) {
			starts++
			return "runtime-assigned-session", nil
		}
		probe, err := book.call(t.Context(), assistantwire.ChannelStartRequest{}, start)
		if err != nil {
			t.Fatal(err)
		}
		req := assistantwire.ChannelStartRequest{
			Epoch:  probe.(assistantwire.ChannelStartResult).Epoch,
			ID:     assistantwire.ChannelStartID(newUUID()),
			Params: &assistantwire.ChannelStartPayload{Text: "first message"},
		}
		if _, err := book.call(t.Context(), req, start); err != nil {
			t.Fatal(err)
		}
		<-time.After(channel.QueuedMost - time.Nanosecond)
		if got, err := book.call(t.Context(), req, start); err != nil || got != "runtime-assigned-session" || starts != 1 {
			t.Fatalf("replay within the window: result %v, error %v, starts %d", got, err, starts)
		}
		<-time.After(time.Nanosecond)
		_, err = book.call(t.Context(), req, start)
		var re *rpc.Error
		if !errors.As(err, &re) || re.Code != assistantwire.CodeChannelStartEpoch || starts != 1 {
			t.Fatalf("expired replay: error %v, starts %d", err, starts)
		}
		if len(book.leases) != 0 || len(book.expiring) != 0 {
			t.Fatal("expired receipt is still retained")
		}
		fresh, err := book.call(t.Context(), assistantwire.ChannelStartRequest{}, start)
		if err != nil {
			t.Fatal(err)
		}
		req.Epoch = fresh.(assistantwire.ChannelStartResult).Epoch
		req.ID = assistantwire.ChannelStartID(newUUID())
		if _, err := book.call(t.Context(), req, start); err != nil || starts != 2 {
			t.Fatalf("new start after pruning: error %v, starts %d", err, starts)
		}
	})
}
