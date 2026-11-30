package devices

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/db/dbtest"
)

func TestIdleCompactionStateSurvivesManagerRestart(t *testing.T) {
	dsn := os.Getenv(dbtest.Env)
	if dsn == "" {
		t.Skip("test database is required")
	}
	ctx := t.Context()
	store, err := db.Open(ctx, dsn, db.AllSets)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	cfg := MachineConfig{ID: "example-idle-machine"}
	since := time.Now().Add(-31 * time.Minute).UTC().Format(time.RFC3339Nano)
	for _, attempted := range []bool{true, false} {
		idle := map[string]any{
			"policy":    map[string]any{"enabled": true, "idle_minutes": 30, "context_tokens": 300000},
			"since":     since,
			"tokens":    450000,
			"attempted": attempted,
			"future":    map[string]any{"keep": true},
		}
		if !attempted {
			idle["since"] = time.Now().UTC().Format(time.RFC3339Nano)
			idle["tokens"] = 90000
			idle["policy"] = map[string]any{"enabled": false, "idle_minutes": 45, "context_tokens": 600000}
		}
		wire, err := json.Marshal(map[string]any{
			"session_id": "example-idle-main",
			"state": map[string]any{
				"launcher": "claude", "cwd": "/example/main", "is_main": true,
				"started_at": time.Now().UTC(), "idle_compaction": idle,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		m := &Machine{d: New(Options{Store: store}), cfg: cfg}
		m.onEvent("state.put", wire)

		// Cross the real manager decoder, SQL write and a fresh manager/DB
		// connection. A node-only JSON round trip cannot catch a dropped field.
		store.Close()
		reopened, err := db.Open(ctx, dsn, db.AllSets)
		if err != nil {
			t.Fatal(err)
		}
		store = reopened
		m = &Machine{d: New(Options{Store: store}), cfg: cfg}
		out, err := m.onRequest(context.Background(), "state.load", json.RawMessage(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(out)
		if err != nil {
			t.Fatal(err)
		}
		var loaded struct {
			Sessions map[string]struct {
				IdleCompaction map[string]any `json:"idle_compaction"`
			} `json:"sessions"`
		}
		if err := json.Unmarshal(raw, &loaded); err != nil {
			t.Fatal(err)
		}
		// Decode the expected wire JSON too, so JSON numbers have matching types.
		wantRaw, _ := json.Marshal(idle)
		var want map[string]any
		if err := json.Unmarshal(wantRaw, &want); err != nil {
			t.Fatal(err)
		}
		if got := loaded.Sessions["example-idle-main"].IdleCompaction; !reflect.DeepEqual(got, want) {
			t.Fatalf("state.load lost idle compaction after restart: got %v, want %v", got, want)
		}
	}
}

type memNodeStateStore struct {
	Store
	sessions map[string]map[string]db.NodeSession
}

func (s *memNodeStateStore) PutNodeSession(_ context.Context, machine, id string, st db.NodeSession) error {
	if s.sessions == nil {
		s.sessions = map[string]map[string]db.NodeSession{}
	}
	if s.sessions[machine] == nil {
		s.sessions[machine] = map[string]db.NodeSession{}
	}
	s.sessions[machine][id] = st
	return nil
}

func (s *memNodeStateStore) NodeSessions(_ context.Context, machine string) (map[string]db.NodeSession, error) {
	out := map[string]db.NodeSession{}
	for id, st := range s.sessions[machine] {
		out[id] = st
	}
	return out, nil
}

func TestAgyIdleUncompactableStateRoundTripsThroughMachineEvents(t *testing.T) {
	store := &memNodeStateStore{Store: newMemStore()} // state.load reads the Persona session filter setting
	cfg := MachineConfig{ID: "example-agy-machine"}
	rowUpdatedAt := time.Date(2026, 11, 29, 1, 0, 0, 0, time.UTC).Format(time.RFC3339Nano)
	uncompactable := map[string]any{"row_updated_at": rowUpdatedAt}
	wire, err := json.Marshal(map[string]any{
		"session_id": "agy-deadbeef-1111-2222-3333-444444444444",
		"state": map[string]any{
			"launcher": "agy", "cwd": "/example/proj",
			"started_at": time.Now().UTC(), "agy_idle_uncompactable": uncompactable,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	m := &Machine{d: New(Options{Store: store}), cfg: cfg}
	m.onEvent("state.put", wire)

	// Fresh Machine reading back via state.load must preserve agy_idle_uncompactable.
	m2 := &Machine{d: New(Options{Store: store}), cfg: cfg}
	out, err := m2.onRequest(context.Background(), "state.load", json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	var loaded struct {
		Sessions map[string]struct {
			AgyIdleUncompactable map[string]any `json:"agy_idle_uncompactable"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(raw, &loaded); err != nil {
		t.Fatal(err)
	}
	if got := loaded.Sessions["agy-deadbeef-1111-2222-3333-444444444444"].AgyIdleUncompactable; !reflect.DeepEqual(got, uncompactable) {
		t.Fatalf("state.load lost agy_idle_uncompactable: got %v, want %v", got, uncompactable)
	}
}

func TestAgyIdleUncompactableStateSurvivesManagerRestart(t *testing.T) {
	dsn := os.Getenv(dbtest.Env)
	if dsn == "" {
		t.Skip("test database is required")
	}
	ctx := t.Context()
	store, err := db.Open(ctx, dsn, db.AllSets)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	cfg := MachineConfig{ID: "example-agy-idle-machine"}
	rowUpdatedAt := time.Date(2026, 11, 29, 1, 0, 0, 0, time.UTC).Format(time.RFC3339Nano)
	for _, uncompactable := range []map[string]any{
		{"row_updated_at": rowUpdatedAt},
		nil,
	} {
		state := map[string]any{
			"launcher": "agy", "cwd": "/example/proj",
			"started_at": time.Now().UTC(),
		}
		if uncompactable != nil {
			state["agy_idle_uncompactable"] = uncompactable
		}
		wire, err := json.Marshal(map[string]any{
			"session_id": "example-agy-session",
			"state":      state,
		})
		if err != nil {
			t.Fatal(err)
		}
		m := &Machine{d: New(Options{Store: store}), cfg: cfg}
		m.onEvent("state.put", wire)

		store.Close()
		reopened, err := db.Open(ctx, dsn, db.AllSets)
		if err != nil {
			t.Fatal(err)
		}
		store = reopened
		m = &Machine{d: New(Options{Store: store}), cfg: cfg}
		out, err := m.onRequest(context.Background(), "state.load", json.RawMessage(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(out)
		if err != nil {
			t.Fatal(err)
		}
		var loaded struct {
			Sessions map[string]struct {
				AgyIdleUncompactable map[string]any `json:"agy_idle_uncompactable"`
			} `json:"sessions"`
		}
		if err := json.Unmarshal(raw, &loaded); err != nil {
			t.Fatal(err)
		}
		if got := loaded.Sessions["example-agy-session"].AgyIdleUncompactable; !reflect.DeepEqual(got, uncompactable) {
			t.Fatalf("state.load lost agy_idle_uncompactable after restart: got %v, want %v", got, uncompactable)
		}
	}
}
