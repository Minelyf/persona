package skydive

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/nwverse/persona/server/internal/proto"
	skydivecore "github.com/nwverse/persona/server/internal/skydive"
)

const maxBodyBytes = 1 << 20

// machinePattern bounds a machine identifier: 1 to 128 characters of letters, digits, dot, underscore, colon, at or
// dash. Every Skydive route refuses anything else before touching the controller map or the host seam.
var machinePattern = regexp.MustCompile(`^[A-Za-z0-9._:@-]{1,128}$`)

func validMachine(machine string) bool {
	return machinePattern.MatchString(machine)
}

func machineRequired(w http.ResponseWriter, machine string) bool {
	if !validMachine(machine) {
		writeJSON(w, http.StatusBadRequest, errorResponse{Code: "bad_machine", Message: "machine must be 1-128 characters of letters, digits, dot, underscore, colon, at or dash"})
		return false
	}
	return true
}

// RegisterRoutes mounts the Skydive control-plane routes on mux. The hub relays these patterns through
// extwire.Routes, so clients and the voice extension reach them through the hub HTTP API.
func RegisterRoutes(mux *http.ServeMux, svc *Service) {
	mux.HandleFunc("GET /api/v1/skydive/state", svc.handleState)
	mux.HandleFunc("POST /api/v1/skydive/mode", svc.handleMode)
	mux.HandleFunc("POST /api/v1/skydive/emergency-stop", svc.handleEmergencyStop)
	mux.HandleFunc("POST /api/v1/skydive/reset", svc.handleReset)
	mux.HandleFunc("POST /api/v1/machines/{mid}/skydive/batch", svc.handleBatch)
}

type stateResponse struct {
	State     skydivecore.State `json:"state"`
	Available bool              `json:"available"`
}

type modeRequest struct {
	Machine          string           `json:"machine"`
	Mode             skydivecore.Mode `json:"mode"`
	LeaseEpoch       int64            `json:"lease_epoch,omitempty"`
	ApprovalRevision int64            `json:"approval_revision,omitempty"`
	Reason           string           `json:"reason,omitempty"`
}

type modeResponse struct {
	Report    skydivecore.Report `json:"report"`
	Available bool               `json:"available"`
}

type emergencyStopRequest struct {
	Machine string `json:"machine"`
	Reason  string `json:"reason,omitempty"`
}

type resetRequest struct {
	Machine string `json:"machine"`
	Reason  string `json:"reason,omitempty"`
}

type batchRequest struct {
	Session      string             `json:"session"`
	Conversation string             `json:"conversation"`
	App          string             `json:"app"`
	Batch        proto.ControlBatch `json:"batch"`
}

type batchResponse struct {
	Receipt proto.ControlBatchReceipt `json:"receipt"`
	State   skydivecore.State         `json:"state"`
}

type errorResponse struct {
	Code    string                     `json:"code"`
	Message string                     `json:"error"`
	State   *skydivecore.State         `json:"state,omitempty"`
	Receipt *proto.ControlBatchReceipt `json:"receipt,omitempty"`
}

func (s *Service) handleState(w http.ResponseWriter, r *http.Request) {
	machine := strings.TrimSpace(r.URL.Query().Get("machine"))
	if machine == "" {
		machine = strings.TrimSpace(r.URL.Query().Get("machine_id"))
	}
	if !machineRequired(w, machine) {
		return
	}
	st, available := s.State(machine)
	writeJSON(w, http.StatusOK, stateResponse{State: st, Available: available})
}

func (s *Service) handleMode(w http.ResponseWriter, r *http.Request) {
	var req modeRequest
	if err := decodeStrict(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, errorResponse{Code: "bad_request", Message: err.Error()})
		return
	}
	if !machineRequired(w, strings.TrimSpace(req.Machine)) {
		return
	}
	req.Machine = strings.TrimSpace(req.Machine)
	report, err := s.SetMode(req.Machine, req.Mode, req.LeaseEpoch, req.ApprovalRevision, req.Reason)
	if err != nil {
		code, status := errorCode(err)
		st := report.State
		writeJSON(w, status, errorResponse{Code: string(code), Message: err.Error(), State: &st})
		return
	}
	_, available := s.State(req.Machine)
	writeJSON(w, http.StatusOK, modeResponse{Report: report, Available: available})
}

func (s *Service) handleEmergencyStop(w http.ResponseWriter, r *http.Request) {
	var req emergencyStopRequest
	if err := decodeStrict(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, errorResponse{Code: "bad_request", Message: err.Error()})
		return
	}
	if !machineRequired(w, strings.TrimSpace(req.Machine)) {
		return
	}
	req.Machine = strings.TrimSpace(req.Machine)
	report := s.EmergencyStop(req.Machine, req.Reason)
	_, available := s.State(req.Machine)
	writeJSON(w, http.StatusOK, modeResponse{Report: report, Available: available})
}

// handleReset leaves the paused or stopped state on an explicit owner action. The route is full-credentials only:
// an extension token must never clear the human preemption or emergency stop latch.
func (s *Service) handleReset(w http.ResponseWriter, r *http.Request) {
	var req resetRequest
	if err := decodeStrict(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, errorResponse{Code: "bad_request", Message: err.Error()})
		return
	}
	if !machineRequired(w, strings.TrimSpace(req.Machine)) {
		return
	}
	req.Machine = strings.TrimSpace(req.Machine)
	st := s.Reset(req.Machine)
	_, available := s.State(req.Machine)
	writeJSON(w, http.StatusOK, stateResponse{State: st, Available: available})
}

func (s *Service) handleBatch(w http.ResponseWriter, r *http.Request) {
	machine := strings.TrimSpace(r.PathValue("mid"))
	if !machineRequired(w, machine) {
		return
	}
	var req batchRequest
	if err := decodeStrict(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, errorResponse{Code: "bad_request", Message: err.Error()})
		return
	}
	outcome, err := s.RunBatch(r.Context(), machine, req.Session, req.Conversation, req.App, req.Batch)
	st := s.Controller(machine).Snapshot()
	if err != nil {
		code, status := errorCode(err)
		if outcome.Code != "" {
			code = outcome.Code
		}
		body := errorResponse{Code: string(code), Message: err.Error(), State: &st}
		if outcome.Receipt.Steps != nil || outcome.Receipt.Executed > 0 || outcome.Receipt.Halted {
			receipt := outcome.Receipt
			body.Receipt = &receipt
		}
		writeJSON(w, status, body)
		return
	}
	writeJSON(w, http.StatusOK, batchResponse{Receipt: outcome.Receipt, State: st})
}

func decodeStrict(r *http.Request, out any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(io.LimitReader(r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("request body must contain one JSON object")
	}
	return nil
}

func errorCode(err error) (skydivecore.ErrorCode, int) {
	var se *skydivecore.Error
	if errors.As(err, &se) {
		switch se.Code {
		case skydivecore.CodeProtectedApp, skydivecore.CodeSecretPlaintext:
			return se.Code, http.StatusForbidden
		case skydivecore.CodeStaleLease, skydivecore.CodeStaleApproval, skydivecore.CodePaused, skydivecore.CodeHumanPreempted:
			return se.Code, http.StatusConflict
		case skydivecore.CodeStopped:
			return se.Code, http.StatusConflict
		case skydivecore.CodeSkydiveUnavail:
			return se.Code, http.StatusConflict
		case skydivecore.CodeBatchInvalid, skydivecore.CodeInvalidMode, skydivecore.CodeLeaseRequired:
			return se.Code, http.StatusBadRequest
		}
		return se.Code, http.StatusBadRequest
	}
	return "failed", http.StatusInternalServerError
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
