package workspace

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/task/taskapp"
	"github.com/nwverse/persona/server/internal/assistant/todo/journey"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/textfmt"
)

const (
	// reportProgressFeedLimit bounds the durable report entries inspected for one full read.
	reportProgressFeedLimit = 20
	// reportProgressTextRunes matches TaskProgress.Text's one-line bound kept when a report is live.
	reportProgressTextRunes = 200
	// feedReportKind is the feed item kind of a supervised task's Agent report.
	feedReportKind = "report"
)

// hydrateReportProgress restores a supervised task's latest recorded Agent report from the durable report items in the
// feed when the live, in-memory Supervision.Progress is missing or older. The report stays Agent wording (reported),
// never verified evidence. Reports before the latest reopen or the latest Agent link are stale and skipped, deferred
// Codex notices and malformed bodies are not reports, and an unreadable feed leaves the projection unknown.
func (c *Component) hydrateReportProgress(ctx context.Context, id string, in *journey.Input) {
	sv := in.Todo.Supervision
	if sv == nil {
		return
	}
	latestLink, hasAgent := latestAgentLink(in.Todo.Agents)
	if !hasAgent {
		return
	}
	store := c.host.Store()
	if store == nil {
		return
	}
	rows, err := store.FeedByRef(ctx, id, []string{feedReportKind}, reportProgressFeedLimit)
	if err != nil {
		c.host.Logf("todo %s: report progress feed: %v", id, err)
		return
	}
	for _, row := range rows {
		if row.At.IsZero() {
			continue
		}
		if reopened := in.Todo.ReopenedAt; !reopened.IsZero() && !row.At.After(reopened) {
			continue
		}
		if !latestLink.IsZero() && row.At.Before(latestLink) {
			continue
		}
		var body assistantwire.FeedReportBody
		if json.Unmarshal(row.Body, &body) != nil || !validReportKind(string(body.Kind)) || taskapp.IsCodexRouteProgress(string(body.Kind), body.Text) {
			continue
		}
		text := textfmt.Clip(textfmt.OneLine(body.Text), reportProgressTextRunes)
		evidence := make([]string, 0, len(body.Evidence))
		for _, item := range body.Evidence {
			if item = strings.TrimSpace(item); item != "" {
				evidence = append(evidence, item)
			}
		}
		if text == "" && len(evidence) == 0 {
			continue
		}
		report := assistantwire.TodoJourneyProgressReport{Evidence: evidence, Text: text, At: row.At.UTC()}
		if sv.Progress != nil && !report.At.After(sv.Progress.At) {
			return
		}
		sv.Progress = &report
		return
	}
}

// latestAgentLink bounds the reports by the latest Agent session the task linked, so a superseded session's report
// cannot return after a restart. A failed start never became a session and does not hide the previous report; a task
// with no linked Agent has no report to attribute.
func latestAgentLink(agents []journey.Agent) (time.Time, bool) {
	if len(agents) == 0 {
		return time.Time{}, false
	}
	var latest time.Time
	for _, agent := range agents {
		if strings.TrimSpace(string(agent.StartError)) != "" {
			continue
		}
		if agent.LinkedAt.After(latest) {
			latest = agent.LinkedAt
		}
	}
	return latest, true
}

func validReportKind(kind string) bool {
	switch kind {
	case "progress", "question", "blocked", "done":
		return true
	default:
		return false
	}
}
