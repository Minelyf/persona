package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/nwverse/persona/server/internal/apierr"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/i18n"
)

// A handoff keeps the exact context a continuation carries and the outcome of its launch.
const (
	handoffStrategyFreshFull        = "fresh_full_summary"
	handoffGeneratorDeterministicV1 = "deterministic_v1"

	handoffDeliveryPending  = "pending"
	handoffDeliveryAccepted = "accepted"
	handoffDeliveryRejected = "rejected"
	handoffDeliveryUnknown  = "unknown"
)

// HandoffSourceRange anchors a transcript contribution to exact sequence numbers.
type HandoffSourceRange struct {
	MachineID string `json:"machine_id"`
	SessionID string `json:"session_id"`
	Agent     string `json:"agent,omitempty"`
	FromSeq   int    `json:"from_seq"`
	ToSeq     int    `json:"to_seq"`
	ItemCount int    `json:"item_count"`
	Truncated bool   `json:"truncated,omitempty"`
}

// HandoffDiffRef records the exact Git workspace snapshot base at handoff time.
type HandoffDiffRef struct {
	Scope     string `json:"scope"`
	BaseHash  string `json:"base_hash,omitempty"`
	BaseShort string `json:"base_short,omitempty"`
	BaseRef   string `json:"base_ref,omitempty"`
	HeadHash  string `json:"head_hash,omitempty"`
	HeadShort string `json:"head_short,omitempty"`
	Branch    string `json:"branch,omitempty"`
	Root      string `json:"root,omitempty"`
	FileCount int    `json:"file_count"`
	Truncated bool   `json:"truncated,omitempty"`
}

// HandoffGap labels a missing, unreadable, or truncated source in a handoff artifact.
type HandoffGap struct {
	Source string `json:"source"`
	Reason string `json:"reason"`
}

// TodoContextHandoff is an auditable handoff record persisted for a to-do continuation.
type TodoContextHandoff struct {
	ID             string               `json:"id"`
	OperationID    string               `json:"operation_id"`
	TodoID         string               `json:"todo_id"`
	SourceMachine  string               `json:"source_machine,omitempty"`
	SourceSession  string               `json:"source_session,omitempty"`
	SourceLauncher string               `json:"source_launcher,omitempty"`
	SourceAgent    string               `json:"source_agent,omitempty"`
	TargetMachine  string               `json:"target_machine,omitempty"`
	TargetSession  string               `json:"target_session,omitempty"`
	TargetLauncher string               `json:"target_launcher,omitempty"`
	TargetAgent    string               `json:"target_agent,omitempty"`
	SourceRanges   []HandoffSourceRange `json:"source_ranges"`
	BriefRevision  string               `json:"brief_revision,omitempty"`
	DiffRef        *HandoffDiffRef      `json:"diff_ref,omitempty"`
	Strategy       string               `json:"strategy"`
	Generator      string               `json:"generator"`
	Summary        string               `json:"summary"`
	MissingSources []HandoffGap         `json:"missing_sources"`
	SupersedesID   string               `json:"supersedes_id,omitempty"`
	DeliveryStatus string               `json:"delivery_status"`
	DeliveryError  string               `json:"delivery_error,omitempty"`
	CreatedAt      time.Time            `json:"created_at"`
	UpdatedAt      time.Time            `json:"updated_at"`
	DeliveredAt    *time.Time           `json:"delivered_at,omitempty"`
}

type todoHandoffRecordStore interface {
	CreateTodoContextHandoff(ctx context.Context, r db.TodoContextHandoffRow) (*db.TodoContextHandoffRow, bool, error)
	UpdateTodoContextHandoffDelivery(ctx context.Context, id, targetMachine, targetSession, targetAgent, status, deliveryError string, at time.Time) (*db.TodoContextHandoffRow, error)
	GetTodoContextHandoff(ctx context.Context, id string) (*db.TodoContextHandoffRow, error)
	GetTodoContextHandoffByOperation(ctx context.Context, todoID, operationID string) (*db.TodoContextHandoffRow, error)
	ListTodoContextHandoffs(ctx context.Context, todoID string) ([]db.TodoContextHandoffRow, error)
}

var _ todoHandoffRecordStore = (*db.DB)(nil)

var errTodoHandoffStore = errors.New("to-do handoff store unavailable")

func (s *Service) todoHandoffDB() todoHandoffRecordStore {
	if st, ok := s.store().(todoHandoffRecordStore); ok {
		return st
	}
	return s.handoffs
}

func (s *Service) persistTodoContextHandoff(ctx context.Context, h TodoContextHandoff) (TodoContextHandoff, bool, error) {
	st := s.todoHandoffDB()
	if st == nil {
		return TodoContextHandoff{}, false, errTodoHandoffStore
	}
	row, created, err := st.CreateTodoContextHandoff(ctx, todoContextHandoffToRow(h))
	if err != nil {
		return TodoContextHandoff{}, false, err
	}
	return todoContextHandoffFromRow(*row), created, nil
}

func (s *Service) recordTodoHandoffDelivery(ctx context.Context, id, machine, session, agent, status, detail string) (TodoContextHandoff, error) {
	st := s.todoHandoffDB()
	if st == nil {
		return TodoContextHandoff{}, errTodoHandoffStore
	}
	row, err := st.UpdateTodoContextHandoffDelivery(ctx, id, machine, session, agent, status, detail, time.Now().UTC())
	if err != nil {
		return TodoContextHandoff{}, err
	}
	if row == nil {
		return TodoContextHandoff{}, errors.New("to-do handoff disappeared before recording delivery")
	}
	return todoContextHandoffFromRow(*row), nil
}

func (s *Service) getTodoContextHandoff(ctx context.Context, id string) (*TodoContextHandoff, error) {
	st := s.todoHandoffDB()
	if st == nil {
		return nil, errTodoHandoffStore
	}
	return readTodoHandoff(st.GetTodoContextHandoff(ctx, id))
}

func (s *Service) getTodoContextHandoffByOp(ctx context.Context, todoID, operationID string) (*TodoContextHandoff, error) {
	st := s.todoHandoffDB()
	if st == nil {
		return nil, errTodoHandoffStore
	}
	return readTodoHandoff(st.GetTodoContextHandoffByOperation(ctx, todoID, operationID))
}

func readTodoHandoff(row *db.TodoContextHandoffRow, err error) (*TodoContextHandoff, error) {
	if row == nil || err != nil {
		return nil, err
	}
	h := todoContextHandoffFromRow(*row)
	return &h, nil
}

func (s *Service) listTodoContextHandoffs(ctx context.Context, todoID string) ([]TodoContextHandoff, error) {
	st := s.todoHandoffDB()
	if st == nil {
		return nil, errTodoHandoffStore
	}
	rows, err := st.ListTodoContextHandoffs(ctx, todoID)
	if err != nil {
		return nil, err
	}
	out := make([]TodoContextHandoff, 0, len(rows))
	for _, row := range rows {
		out = append(out, todoContextHandoffFromRow(row))
	}
	return out, nil
}

func (s *Service) latestTodoContextHandoff(ctx context.Context, todoID string) *TodoContextHandoff {
	list, err := s.listTodoContextHandoffs(ctx, todoID)
	if err != nil || len(list) == 0 {
		return nil
	}
	return &list[0]
}

func todoContextHandoffToRow(h TodoContextHandoff) db.TodoContextHandoffRow {
	sr, _ := json.Marshal(nonNilSlice(h.SourceRanges))
	ms, _ := json.Marshal(nonNilSlice(h.MissingSources))
	var dr json.RawMessage
	if h.DiffRef != nil {
		dr, _ = json.Marshal(h.DiffRef)
	}
	return db.TodoContextHandoffRow{
		ID:             h.ID,
		OperationID:    h.OperationID,
		TodoID:         h.TodoID,
		SourceMachine:  h.SourceMachine,
		SourceSession:  h.SourceSession,
		SourceLauncher: h.SourceLauncher,
		SourceAgent:    h.SourceAgent,
		TargetMachine:  h.TargetMachine,
		TargetSession:  h.TargetSession,
		TargetLauncher: h.TargetLauncher,
		TargetAgent:    h.TargetAgent,
		SourceRanges:   sr,
		BriefRevision:  h.BriefRevision,
		DiffRef:        dr,
		Strategy:       h.Strategy,
		Generator:      h.Generator,
		Summary:        h.Summary,
		MissingSources: ms,
		SupersedesID:   h.SupersedesID,
		DeliveryStatus: h.DeliveryStatus,
		DeliveryError:  h.DeliveryError,
		CreatedAt:      h.CreatedAt,
		UpdatedAt:      h.UpdatedAt,
		DeliveredAt:    h.DeliveredAt,
	}
}

func todoContextHandoffFromRow(r db.TodoContextHandoffRow) TodoContextHandoff {
	h := TodoContextHandoff{
		ID:             r.ID,
		OperationID:    r.OperationID,
		TodoID:         r.TodoID,
		SourceMachine:  r.SourceMachine,
		SourceSession:  r.SourceSession,
		SourceLauncher: r.SourceLauncher,
		SourceAgent:    r.SourceAgent,
		TargetMachine:  r.TargetMachine,
		TargetSession:  r.TargetSession,
		TargetLauncher: r.TargetLauncher,
		TargetAgent:    r.TargetAgent,
		SourceRanges:   []HandoffSourceRange{},
		BriefRevision:  r.BriefRevision,
		Strategy:       r.Strategy,
		Generator:      r.Generator,
		Summary:        r.Summary,
		MissingSources: []HandoffGap{},
		SupersedesID:   r.SupersedesID,
		DeliveryStatus: r.DeliveryStatus,
		DeliveryError:  r.DeliveryError,
		CreatedAt:      r.CreatedAt,
		UpdatedAt:      r.UpdatedAt,
		DeliveredAt:    r.DeliveredAt,
	}
	if len(r.SourceRanges) > 0 {
		_ = json.Unmarshal(r.SourceRanges, &h.SourceRanges)
		if h.SourceRanges == nil {
			h.SourceRanges = []HandoffSourceRange{}
		}
	}
	if len(r.DiffRef) > 0 && string(r.DiffRef) != "null" {
		var dr HandoffDiffRef
		if json.Unmarshal(r.DiffRef, &dr) == nil {
			h.DiffRef = &dr
		}
	}
	if len(r.MissingSources) > 0 {
		_ = json.Unmarshal(r.MissingSources, &h.MissingSources)
		if h.MissingSources == nil {
			h.MissingSources = []HandoffGap{}
		}
	}
	return h
}

func nonNilSlice[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

type todoHandoffPostRequest struct {
	OperationID           string `json:"operation_id"`
	Machine               string `json:"machine"`
	Launcher              string `json:"launcher"`
	Model                 string `json:"model,omitempty"`
	Effort                string `json:"effort,omitempty"`
	Prompt                string `json:"prompt,omitempty"`
	Permission            string `json:"permission,omitempty"`
	Preview               bool   `json:"preview,omitempty"`
	Regenerate            bool   `json:"regenerate,omitempty"`
	DeferOnMissingSources bool   `json:"defer_on_missing_sources,omitempty"`

	// Set only by the batch worker. An HTTP request for a single to-do cannot choose a different predecessor.
	expectedSource SessionRef
}

func (s *Service) todoHandoffRoutes() {
	// GET /api/v1/todos/{id}/handoffs: inspect all persisted context handoff artifacts for a to-do.
	// Full owner credentials only; extensions cannot read predecessor transcript/diff handoffs.
	s.handle("GET /api/v1/todos/{id}/handoffs", func(w http.ResponseWriter, r *http.Request) {
		if !fullRole(r) {
			apierr.Write(w, http.StatusForbidden, errors.New("full credentials required to inspect to-do handoffs"))
			return
		}
		id := r.PathValue("id")
		if err := s.ensureTodosLoaded(r.Context()); err != nil {
			apierr.Write(w, http.StatusServiceUnavailable, errTodosUnavailable)
			return
		}
		if _, ok := s.todoNow(id); !ok {
			apierr.WriteCode(w, http.StatusNotFound, "todo_not_found", i18n.Err("assistant-todos.not_found"))
			return
		}
		list, err := s.listTodoContextHandoffs(r.Context(), id)
		if err != nil {
			apierr.Write(w, http.StatusServiceUnavailable, err)
			return
		}
		apierr.WriteJSON(w, map[string]any{"handoffs": list})
	})

	// POST /api/v1/todos/{id}/handoff: owner-approved continuation of a to-do onto another provider or
	// launcher without requiring a response from the previous model.
	s.handle("POST /api/v1/todos/{id}/handoff", func(w http.ResponseWriter, r *http.Request) {
		if !fullRole(r) {
			apierr.Write(w, http.StatusForbidden, errors.New("full credentials required to hand off a to-do"))
			return
		}
		var req todoHandoffPostRequest
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		}
		res, status, code, err := s.executeOwnerTodoHandoff(ownerStart(r.Context()), r.PathValue("id"), req)
		if err != nil {
			if res != nil {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"error":   err.Error(),
					"code":    code,
					"handoff": res,
				})
				return
			}
			if code != "" {
				apierr.WriteCode(w, status, code, err)
				return
			}
			apierr.Write(w, status, err)
			return
		}
		if status != 0 && status != http.StatusOK {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			payload := map[string]any{"handoff": res}
			if code != "" {
				payload["code"] = code
			}
			_ = json.NewEncoder(w).Encode(payload)
			return
		}
		apierr.WriteJSON(w, map[string]any{"handoff": res})
	})
}
