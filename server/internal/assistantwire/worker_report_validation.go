package assistantwire

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

// ValidateReportKind checks the normalized report kind and returns an actionable error when invalid.
func ValidateReportKind(kind string) error {
	if WorkerReportKind(kind).Valid() {
		return nil
	}
	if kind == "" {
		return fmt.Errorf(`kind must be progress, question, blocked or done; required fields: "kind" and "text"; example: %s`, WorkerReportMinimalExample)
	}
	return fmt.Errorf(`kind must be progress, question, blocked or done (got %q); example: %s`, kind, WorkerReportMinimalExample)
}

// ValidateReportText trims the report body and returns an actionable error when empty.
func ValidateReportText(raw string) (string, error) {
	full := strings.TrimSpace(raw)
	if full == "" {
		return "", fmt.Errorf(`text is empty; required fields: "kind" and non-empty "text"; example: %s`, WorkerReportMinimalExample)
	}
	return full, nil
}

// AdmitReportFindings checks findings after the caller has resolved the effective report kind.
func AdmitReportFindings(a *WorkerReportArgs) error {
	if a.Findings == nil || a.Handoff == nil && (a.Kind == "done" || a.Kind == "blocked") {
		return nil
	}
	if len(*a.Findings) != 0 {
		return errors.New(`investigation findings are for the task's done or blocked report (not progress, question, or handoff_receipt); keep the current kind, omit "findings" and put the details in "text" and "evidence"`)
	}
	a.Findings = nil
	return nil
}

// ValidInvestigationFindingID reports whether id is a valid 1-48 ASCII identifier for a finding.
func ValidInvestigationFindingID(id string) bool {
	return id != "" && len(id) <= 48 && !strings.ContainsFunc(id, func(c rune) bool {
		return !(c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c == '-' || c == '_')
	})
}

// DecodeReportedFinding accepts alternate action names only at report ingress.
// The ledger and the tool schema always use next.
func DecodeReportedFinding(raw json.RawMessage, seen map[string]bool) (string, string, string, string, error) {
	var f struct {
		ID         string `json:"id"`
		Summary    string `json:"summary"`
		Next       string `json:"next"`
		Source     string `json:"source"`
		NextStep   string `json:"next_step"`
		NextAction string `json:"next_action"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		return "", "", "", "", fmt.Errorf("findings require id, summary, next and source: %w", err)
	}
	for _, alias := range []string{f.NextStep, f.NextAction} {
		if alias == "" {
			continue
		}
		if f.Next != "" && strings.TrimSpace(f.Next) != strings.TrimSpace(alias) {
			return "", "", "", "", fmt.Errorf("finding %q has conflicting next actions. Send only findings[].next", f.ID)
		}
		f.Next = alias
	}
	return CleanInvestigationFinding(f.ID, f.Summary, f.Next, f.Source, seen)
}

// CleanInvestigationFinding normalizes and validates one reported investigation finding.
func CleanInvestigationFinding(id, summary, next, source string, seen map[string]bool) (string, string, string, string, error) {
	id = strings.TrimSpace(id)
	summary = strings.Join(strings.Fields(summary), " ")
	next = strings.Join(strings.Fields(next), " ")
	source = strings.Join(strings.Fields(source), " ")
	var problems []string
	if !ValidInvestigationFindingID(id) {
		id = "" // An invalid ID can contain arbitrary report text.
		problems = append(problems, `a finding id must be 1–48 ASCII letters, digits, hyphens or underscores (e.g. "finding-1")`)
	}
	if seen[id] {
		problems = append(problems, "duplicate id")
	}
	if summary == "" {
		problems = append(problems, "missing summary")
	}
	if next == "" {
		problems = append(problems, "missing next")
	} else if utf8.RuneCountInString(next) > 200 {
		problems = append(problems, "next exceeds 200 characters")
	}
	if source == "" {
		problems = append(problems, "missing source")
	}
	if len(problems) > 0 {
		return "", "", "", "", fmt.Errorf(`finding %q (%s) needs a unique id, summary, next (the action, up to 200 characters), and source; expected {"id":"finding-1","summary":"...","next":"...","source":"..."}`, id, strings.Join(problems, ", "))
	}
	seen[id] = true
	return id, summary, next, source, nil
}

// ReadTaskRuntimeReport validates a structured task runtime phase and optional wait state at admission.
func ReadTaskRuntimeReport(phase *TaskPhase, wait *TaskWaitState) (TaskPhase, error) {
	const waitExample = `{"waiting_on":"external","wait_target":{"ref":"https://example.com/checks","kind":"url"},"reason":"Awaiting checks"}`
	var p TaskPhase
	if phase != nil {
		p = TaskPhase(strings.ToLower(strings.TrimSpace(string(*phase))))
		if !p.Valid() {
			return "", fmt.Errorf(`phase must be preparing, working, waiting, reviewing or done (got %q)`, p)
		}
	}
	if wait == nil {
		return p, nil
	}
	wait.WaitingOn = WaitKind(strings.ToLower(strings.TrimSpace(string(wait.WaitingOn))))
	if !wait.WaitingOn.Valid() {
		return "", fmt.Errorf(`wait_state.waiting_on must be user, external, dependency or date (got %q); expected wait_state: %s`, wait.WaitingOn, waitExample)
	}
	if p != "" && p != TaskPhaseWaiting {
		return "", errors.New(`wait_state requires phase waiting (set "phase":"waiting", or omit "wait_state" for a non-waiting phase)`)
	}
	target := &wait.Target
	target.Kind = WaitTargetKind(strings.ToLower(strings.TrimSpace(string(target.Kind))))
	if target.Kind != "" && !target.Kind.Valid() {
		return "", fmt.Errorf(`wait_target.kind must be todo, pr, issue, chat, url or time (got %q); expected wait_state: %s`, target.Kind, waitExample)
	}
	target.Ref = strings.TrimSpace(target.Ref)
	if target.Ref == "" && !wait.Until.IsZero() {
		target.Kind, target.Ref = WaitTargetTime, wait.Until.UTC().Format(time.RFC3339Nano)
	}
	wait.Reason = strings.TrimSpace(wait.Reason)
	if target.Ref == "" || len(target.Ref) > 600 || wait.Reason == "" || len(wait.Reason) > 600 {
		return "", fmt.Errorf(`wait_target.ref and wait_state.reason are required and can hold up to 600 bytes; expected wait_state: %s`, waitExample)
	}
	wait.Until = wait.Until.UTC()
	return TaskPhaseWaiting, nil
}

// AdmitReportEnvelope checks the common envelope after resolving the effective report kind.
func AdmitReportEnvelope(a *WorkerReportArgs) (string, error) {
	if err := ValidateReportKind(string(a.Kind)); err != nil {
		return "", err
	}
	text, err := ValidateReportText(a.Text)
	if err != nil {
		return "", err
	}
	if err := AdmitReportFindings(a); err != nil {
		return "", err
	}
	if a.Watch != nil && a.Kind != WorkerReportBlocked {
		return "", errors.New("watch is allowed only on a blocked report; omit watch here")
	}
	return text, nil
}

// PreflightWorkerReport checks a decoded report before durable admission. Task scope,
// assignment, observed heads and workspace-relative paths still require the hub.
func PreflightWorkerReport(a WorkerReportArgs) error {
	if _, err := AdmitReportEnvelope(&a); err != nil {
		return err
	}
	if _, err := ReadTaskRuntimeReport(a.Phase, a.Wait); err != nil {
		return err
	}
	if h := a.Handoff; h != nil {
		if a.Kind != WorkerReportDone && a.Kind != WorkerReportBlocked || strings.TrimSpace(string(h.TodoID)) == "" || strings.TrimSpace(string(h.ID)) == "" {
			return fmt.Errorf("handoff_receipt requires kind done or blocked and the original receipt; example: %s", workerReportHandoffExample)
		}
		if a.Phase != nil || a.Wait != nil || strings.TrimSpace(a.PR) != "" {
			return errors.New("omit phase, wait_state and delivery_pr on a handoff_receipt; send task updates separately")
		}
		return nil
	}
	if a.Findings != nil {
		if len(*a.Findings) > 30 {
			return errors.New("report at most 30 investigation findings")
		}
		seen := make(map[string]bool)
		for i, raw := range *a.Findings {
			if _, _, _, _, err := DecodeReportedFinding(raw, seen); err != nil {
				return fmt.Errorf("findings[%d]: %w", i+1, err)
			}
		}
	}
	seen := make(map[int]bool)
	for i, r := range a.Criteria {
		if r.Number < 1 || seen[r.Number] {
			return fmt.Errorf("criteria[%d].number must be a unique one-based done_when position; example: %s", i+1, workerReportCriteriaExample)
		}
		seen[r.Number] = true
		switch r.State {
		case "pending":
		case "met", "not_met":
			if strings.TrimSpace(r.Evidence) == "" && len(r.Artifacts) == 0 {
				return fmt.Errorf("criteria[%d].evidence needs a non-empty string or supply artifacts; example: %s", i+1, workerReportCriteriaExample)
			}
		default:
			return fmt.Errorf("criteria[%d].state must be pending, met or not_met; example: %s", i+1, workerReportCriteriaExample)
		}
		if len(r.Artifacts) > 8 {
			return fmt.Errorf("criteria[%d].artifacts accepts at most 8 entries", i+1)
		}
		for j, artifact := range r.Artifacts {
			if err := preflightArtifact(artifact); err != nil {
				return fmt.Errorf("criteria[%d].artifacts[%d].%w", i+1, j+1, err)
			}
		}
	}
	return nil
}

func preflightArtifact(a CriterionArtifact) error {
	if !a.Kind.Valid() {
		return errors.New("kind must be pr, file, image, url or deploy")
	}
	if a.URL != "" || a.Kind == CriterionArtifactKindURL || a.Kind == CriterionArtifactKindPr {
		u, err := url.Parse(a.URL)
		if err != nil || u.Hostname() == "" || u.User != nil || u.Scheme != "https" && u.Scheme != "http" {
			return errors.New(`url requires a full HTTP(S) URL without credentials; for a reference use {"kind":"url","url":"https://example.com"}`)
		}
	}
	if (a.Kind == CriterionArtifactKindFile || a.Kind == CriterionArtifactKindImage) && strings.TrimSpace(a.Path) == "" {
		return fmt.Errorf("path is required; example: %s", workerReportFileArtifactExample)
	}
	if a.Kind == CriterionArtifactKindDeploy && strings.TrimSpace(a.Build) == "" {
		return errors.New("build must identify the checked deployment version")
	}
	return nil
}
