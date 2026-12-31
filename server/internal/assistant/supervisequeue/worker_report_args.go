package supervisequeue

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/textfmt"
)

// ErrFindingsRequireOptIn is returned when a non-empty findings list is sent on an ordinary writable task.
var ErrFindingsRequireOptIn = errors.New(`report_to_supervisor findings require a task started with multi_issue_report: true (or a read-only task); omit "findings" on ordinary writable tasks and put those details in "text" and "evidence" (example: {"kind":"done","text":"...","evidence":["..."]})`)

// DecodeWorkerReport keeps the hub admission entry point while the contract-level decoder is
// shared with the node's local report preflight.
func DecodeWorkerReport(raw []byte) (assistantwire.WorkerReportArgs, error) {
	a, err := assistantwire.DecodeWorkerReport(raw)
	if err != nil {
		a = rejectedReportIdentity(raw)
	}
	return a, err
}

// ValidateReportKind checks the normalized report kind and returns an actionable error when invalid.
func ValidateReportKind(kind string) error {
	return assistantwire.ValidateReportKind(kind)
}

// ValidateReportText trims the report body and returns an actionable error when empty.
func ValidateReportText(raw string) (string, error) {
	return assistantwire.ValidateReportText(raw)
}

// AdmitReportFindings checks findings after the caller has resolved the effective report kind.
func AdmitReportFindings(a *assistantwire.WorkerReportArgs) error {
	return assistantwire.AdmitReportFindings(a)
}

// AdmitInvestigationOptIn validates non-empty findings against stage readonly status and investigation opt-in.
// Readonly stages auto-initialize Supervision.Investigation during recordInvestigationFindings.
func AdmitInvestigationOptIn(a assistantwire.WorkerReportArgs, readonly, hasInvestigation bool) error {
	if a.Findings != nil && len(*a.Findings) > 0 && !readonly && !hasInvestigation {
		return ErrFindingsRequireOptIn
	}
	return nil
}

// ErrInvalidReport marks a correctable refusal, distinct from an unconfirmed delivery.
var ErrInvalidReport = errors.New("report_to_supervisor rejected the arguments")

// InvalidReport retains the original field guidance and any underlying sentinel.
func InvalidReport(err error) error {
	if errors.Is(err, ErrInvalidReport) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrInvalidReport, err)
}

// ReportToolResult distinguishes a corrected submission from retrying the same delivery.
func ReportToolResult(res string, err error) proto.ToolResult {
	if errors.Is(err, ErrReportPending) {
		return proto.ErrorResult(proto.ToolErrorUnavailable, ErrReportPending.Error(), 0)
	}
	var limited ReportRateLimitError
	if errors.As(err, &limited) {
		return proto.ErrorResult(proto.ToolErrorRateLimited, limited.Error(), limited.RetryAfterSeconds())
	}
	if errors.Is(err, ErrInvalidReport) {
		return proto.ErrorResult(proto.ToolErrorInvalidArguments, err.Error()+"\nCorrect the arguments and call report_to_supervisor again without --op-id.", 0)
	}
	if err != nil {
		return proto.TextResult(err.Error(), true)
	}
	return proto.TextResult(res, false)
}

// rejectedReportIdentity recovers only the fields needed to route a decode failure
// from an older outbox. Never use a partial decode to apply a task update or handoff.
func rejectedReportIdentity(raw []byte) assistantwire.WorkerReportArgs {
	var r struct {
		ID      assistantwire.WorkerReportID `json:"report_id"`
		Task    string                       `json:"report_todo_id"`
		At      time.Time                    `json:"reported_at"`
		Text    string                       `json:"text"`
		Handoff json.RawMessage              `json:"handoff_receipt"`
	}
	if json.Unmarshal(raw, &r) != nil || r.ID == "" || len(r.Handoff) != 0 {
		return assistantwire.WorkerReportArgs{}
	}
	a := assistantwire.WorkerReportArgs{ReportID: r.ID, ReportTask: r.Task, ReportedAt: r.At}
	a.Text = r.Text
	return a
}

// ReportRejectionNotice is for the authorized supervisor feed only. Device pushes
// keep their existing content-free template.
func ReportRejectionNotice(lang i18n.Lang, cause error, summary string) string {
	title, body := i18n.DeadLetterAlertText(lang, "arguments", "", "")
	return title + "\n" + body + "\n" + textfmt.Clip(textfmt.OneLine(cause.Error()), 600) + "\n" + textfmt.Clip(textfmt.OneLine(summary), 300)
}
