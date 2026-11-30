package devices

import (
	"context"
	"slices"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/proto"
)

type metricFaultStore struct {
	*metricsMemStore
	insert func(context.Context, []db.MachineSample) error
}

func (s metricFaultStore) InsertMetrics(ctx context.Context, samples []db.MachineSample) ([]error, error) {
	return nil, s.insert(ctx, samples)
}

func TestMetricsWriteSurvivesCheckpoint(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := New(Options{})
		d.metricsWait = 0
		sample := db.MachineSample{Machine: "box", Sample: proto.MetricSample{T: 10}}
		d.metricWrites <- sample
		ready := time.Now().Add(37 * time.Second)
		saved := make(chan db.MachineSample, 1)
		attempts := 0
		st := metricFaultStore{insert: func(ctx context.Context, samples []db.MachineSample) error {
			attempts++
			if attempts == 1 {
				return syscall.ECONNRESET
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Until(ready)):
				saved <- samples[0]
				return nil
			}
		}}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { defer close(done); d.writeMetrics(ctx, st) }()
		defer func() { cancel(); <-done }()
		select {
		case got := <-saved:
			if got.Machine != sample.Machine || got.Sample.T != sample.Sample.T {
				t.Fatalf("saved the wrong sample: %+v", got)
			}
		case <-time.After(45 * time.Second):
			t.Fatal("sample lost after checkpoint")
		}
	})
}

func TestMetricsWriteCancelsAndDrainsInFlightBatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := New(Options{})
		d.metricsWait = 0
		d.metricWrites <- db.MachineSample{Machine: "one", Sample: proto.MetricSample{T: 10}}
		started := make(chan struct{})
		var writes [][]string
		st := metricFaultStore{insert: func(ctx context.Context, samples []db.MachineSample) error {
			var machines []string
			for _, sample := range samples {
				machines = append(machines, sample.Machine)
			}
			writes = append(writes, machines)
			if len(writes) == 1 {
				close(started)
			}
			<-ctx.Done()
			return ctx.Err()
		}}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan struct{})
		go func() { defer close(done); d.writeMetrics(ctx, st) }()
		<-started
		d.metricWrites <- db.MachineSample{Machine: "two", Sample: proto.MetricSample{T: 10}}
		stopped := time.Now()
		cancel()
		<-done
		if len(writes) != 2 || !slices.Equal(writes[1], []string{"one", "two"}) {
			t.Fatalf("drained writes = %v", writes)
		}
		if elapsed := time.Since(stopped); elapsed > metricsStopWrite {
			t.Fatalf("shutdown took %v, want at most %v", elapsed, metricsStopWrite)
		}
	})
}
