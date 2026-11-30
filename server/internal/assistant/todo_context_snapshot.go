package assistant

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/lazyre"
	"github.com/nwverse/persona/server/internal/prompts"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/textfmt"
	"github.com/nwverse/persona/server/internal/transcript"
)

const (
	todoHandoffMaxRunes          = 12000
	todoHandoffTranscriptLimit   = 200
	todoHandoffTranscriptTimeout = 10 * time.Second
	todoHandoffDiffTimeout       = 15 * time.Second
)

var (
	todoHandoffReminderRe = lazyre.New(`(?s)<system-reminder\b[^>]*>.*?</system-reminder>`)
	todoHandoffDataURIRe  = lazyre.New(`data:image/[\w.+-]+;base64,[A-Za-z0-9+/=]+`)
	todoHandoffPatchRe    = lazyre.New(`(?m)^\*\*\* (?:Add File|Update File|Delete File|Move to): (.+)$`)
	todoHandoffExitRe     = lazyre.New(`(?i)\bexit(?:ed)?(?:\s+code)?[:\s]+(-?\d+)`)
	todoHandoffFailRe     = lazyre.New(`\bFAIL\s+(\S+)`)
)

type todoHandoffRenderLevel struct {
	requestCap  int
	decisionCap int
	turnCount   int
	turnCap     int
	fileCap     int
	cmdCap      int
	diffFileCap int
}

var todoHandoffRenderLevels = []todoHandoffRenderLevel{
	{requestCap: 1200, decisionCap: 20, turnCount: 8, turnCap: 600, fileCap: 25, cmdCap: 12, diffFileCap: 40},
	{requestCap: 800, decisionCap: 15, turnCount: 6, turnCap: 400, fileCap: 18, cmdCap: 8, diffFileCap: 25},
	{requestCap: 400, decisionCap: 10, turnCount: 4, turnCap: 240, fileCap: 12, cmdCap: 6, diffFileCap: 15},
	{requestCap: 240, decisionCap: 6, turnCount: 2, turnCap: 160, fileCap: 8, cmdCap: 4, diffFileCap: 10},
	{requestCap: 160, decisionCap: 4, turnCount: 1, turnCap: 120, fileCap: 5, cmdCap: 3, diffFileCap: 5},
}

type todoHandoffBuildInput struct {
	todo           Todo
	source         todoPredecessorInfo
	brief          *TaskBrief
	targetMachine  string
	targetLauncher string
	targetAgent    string
	targetCwd      string
	operationID    string
	supersedesID   string
}

func handoffBriefRevision(brief *TaskBrief) string {
	if brief == nil {
		return ""
	}
	return brief.ID + "@" + brief.scopeRevision().UTC().Format(time.RFC3339Nano)
}

// buildTodoContextHandoff reads a point-in-time snapshot. Transcript and workspace reads
// enrich the brief and decisions when available, and record gaps otherwise.
func (s *Service) buildTodoContextHandoff(ctx context.Context, in todoHandoffBuildInput) TodoContextHandoff {
	now := time.Now().UTC()
	h := TodoContextHandoff{
		ID:             "handoff_" + randomHex(8),
		OperationID:    in.operationID,
		TodoID:         in.todo.ID,
		SourceMachine:  in.source.agent.MachineID,
		SourceSession:  in.source.agent.SessionID,
		SourceLauncher: in.source.launcher(),
		SourceAgent:    in.source.agentKind(),
		TargetMachine:  in.targetMachine,
		TargetLauncher: in.targetLauncher,
		TargetAgent:    in.targetAgent,
		BriefRevision:  handoffBriefRevision(in.brief),
		Strategy:       handoffStrategyFreshFull,
		Generator:      handoffGeneratorDeterministicV1,
		SupersedesID:   in.supersedesID,
		DeliveryStatus: handoffDeliveryPending,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	data := prompts.TodoContextHandoff{
		HandoffID: h.ID, OperationID: h.OperationID, TodoID: h.TodoID,
		TodoTitle: clip(oneLine(in.todo.Title), 140),
		Strategy:  h.Strategy, Generator: h.Generator, SupersedesID: h.SupersedesID,
		SourceMachine: h.SourceMachine, SourceSession: h.SourceSession, SourceLauncher: h.SourceLauncher, SourceAgent: h.SourceAgent,
		TargetMachine: h.TargetMachine, TargetLauncher: h.TargetLauncher, TargetAgent: h.TargetAgent,
		BriefRevision: h.BriefRevision, KnownFailure: clip(oneLine(in.source.session.TurnError), 240),
		DiffScope: proto.ReviewUncommitted,
	}
	goal := in.todo.Title
	if brief := in.brief; brief != nil {
		goal, data.Criteria, data.OutOfBounds = brief.Goal, brief.Criteria, brief.OutOfBounds
		if brief.Request != nil {
			data.Request = strings.TrimSpace(brief.Request.Text)
		}
	} else {
		h.MissingSources = append(h.MissingSources, HandoffGap{"brief", "no task brief is recorded for this to-do"})
	}
	data.Goal = clip(oneLine(goal), 300)
	data.Decisions = s.readHandoffDecisions(ctx, &h)
	s.enrichHandoffTranscript(ctx, &h, &data)
	s.enrichHandoffWorkspace(ctx, &h, &data, cmp.Or(in.targetMachine, h.SourceMachine), cmp.Or(in.targetCwd, in.source.cwd()))
	for _, gap := range h.MissingSources {
		data.MissingSources = append(data.MissingSources, prompts.TodoContextGap(gap))
	}
	h.Summary = renderHandoffSnapshot(data)
	h.SourceRanges, h.MissingSources = nonNilSlice(h.SourceRanges), nonNilSlice(h.MissingSources)
	return h
}

func (s *Service) readHandoffDecisions(ctx context.Context, h *TodoContextHandoff) []prompts.TodoContextDecision {
	st := s.todoDB()
	if st == nil {
		return nil
	}
	var rows []db.TodoDecisionRow
	for _, id := range s.continuationTodos(h.TodoID) {
		part, err := st.ListTodoDecisions(ctx, id, false)
		if err != nil {
			h.MissingSources = append(h.MissingSources, HandoffGap{
				"decisions", fmt.Sprintf("could not read decisions for %s: %s", id, clip(oneLine(err.Error()), 120)),
			})
			continue
		}
		rows = append(rows, part...)
	}
	slices.SortFunc(rows, func(a, b db.TodoDecisionRow) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), strings.Compare(a.ID, b.ID))
	})
	decisions := make([]prompts.TodoContextDecision, 0, len(rows))
	for _, r := range rows {
		by := "user"
		if r.Source == db.DecisionAgent || r.Source == db.DecisionOutcome {
			by = "agent"
		}
		decisions = append(decisions, prompts.TodoContextDecision{
			By: by, Question: clip(oneLine(r.Question), 160), Choice: clip(oneLine(r.Choice), 200), Reason: clip(oneLine(r.Reason), 160),
		})
	}
	return decisions
}

func (s *Service) enrichHandoffTranscript(ctx context.Context, h *TodoContextHandoff, data *prompts.TodoContextHandoff) {
	if h.SourceMachine == "" || h.SourceSession == "" {
		h.MissingSources = append(h.MissingSources, HandoffGap{"transcript", "no predecessor session was linked to this to-do"})
		return
	}
	read, cancel := context.WithTimeout(ctx, todoHandoffTranscriptTimeout)
	defer cancel()
	var page struct {
		Items   []proto.Item `json:"items"`
		HasMore bool         `json:"has_more"`
	}
	err := s.call(read, h.SourceMachine, DeviceSessionItems, map[string]any{
		"session_id": h.SourceSession, "limit": todoHandoffTranscriptLimit, "lazy_images": true,
	}, &page)
	if err != nil {
		h.MissingSources = append(h.MissingSources, HandoffGap{
			"transcript", fmt.Sprintf("could not read predecessor transcript %s/%s: %s", h.SourceMachine, short(h.SourceSession), clip(oneLine(err.Error()), 120)),
		})
		return
	}
	if len(page.Items) == 0 {
		h.MissingSources = append(h.MissingSources, HandoffGap{
			"transcript", fmt.Sprintf("predecessor transcript %s/%s had no readable items", h.SourceMachine, short(h.SourceSession)),
		})
		return
	}
	r := HandoffSourceRange{
		MachineID: h.SourceMachine, SessionID: h.SourceSession, Agent: h.SourceAgent,
		FromSeq: page.Items[0].Seq, ToSeq: page.Items[len(page.Items)-1].Seq, ItemCount: len(page.Items), Truncated: page.HasMore,
	}
	for _, item := range page.Items {
		if item.Seq > 0 && (r.FromSeq == 0 || item.Seq < r.FromSeq) {
			r.FromSeq = item.Seq
		}
		r.ToSeq = max(r.ToSeq, item.Seq)
	}
	h.SourceRanges = append(h.SourceRanges, r)
	data.SourceRanges = append(data.SourceRanges, prompts.TodoContextSourceRange(r))
	if page.HasMore {
		h.MissingSources = append(h.MissingSources, HandoffGap{
			"transcript", fmt.Sprintf("earlier transcript items before seq %d were omitted (capped at latest %d items)", r.FromSeq, r.ItemCount),
		})
	}
	data.Files, data.Commands, data.Failed, data.RecentTurns = extractTodoHandoffTranscript(page.Items)
}

func (s *Service) enrichHandoffWorkspace(ctx context.Context, h *TodoContextHandoff, data *prompts.TodoContextHandoff, machine, cwd string) {
	if machine == "" || cwd == "" {
		h.MissingSources = append(h.MissingSources, HandoffGap{"git_diff", "no workspace directory is recorded for this to-do"})
		return
	}
	read, cancel := context.WithTimeout(ctx, todoHandoffDiffTimeout)
	defer cancel()
	var rev proto.GitReview
	if err := s.call(read, machine, "git.review", proto.GitReviewRequest{Cwd: cwd, Scope: proto.ReviewUncommitted}, &rev); err != nil {
		h.MissingSources = append(h.MissingSources, HandoffGap{
			"git_diff", fmt.Sprintf("could not read workspace diff at %s on %s: %s", cwd, machine, clip(oneLine(err.Error()), 120)),
		})
		return
	}
	h.DiffRef = &HandoffDiffRef{
		Scope: cmp.Or(rev.Scope, proto.ReviewUncommitted), Root: rev.Root, FileCount: len(rev.Files), Truncated: rev.Truncated,
		BaseHash: rev.Base.Hash, BaseShort: rev.Base.Short, BaseRef: rev.Base.Ref,
	}
	if rev.Head != nil {
		h.DiffRef.HeadHash, h.DiffRef.HeadShort, h.DiffRef.Branch = rev.Head.Hash, rev.Head.Short, rev.Head.Branch
		data.DiffHead, data.DiffBranch = cmp.Or(rev.Head.Short, rev.Head.Hash), rev.Head.Branch
	}
	data.DiffBase = handoffDiffBase(rev.Base)
	for _, f := range rev.Files {
		path := f.Path
		if f.OldPath != "" && f.OldPath != f.Path {
			path = f.OldPath + " -> " + path
		}
		line := f.Status + " " + path
		switch {
		case f.Refused:
			line += " [refused]"
		case f.Binary:
			line += " [binary]"
		case f.Added > 0 || f.Deleted > 0:
			line += fmt.Sprintf(" (+%d/-%d)", f.Added, f.Deleted)
		}
		data.DiffFiles = append(data.DiffFiles, line)
	}
	data.DiffTruncated = rev.Truncated
	if rev.Truncated {
		h.MissingSources = append(h.MissingSources, HandoffGap{
			"git_diff", fmt.Sprintf("workspace diff was truncated at %d files", len(rev.Files)),
		})
	}
}

func handoffDiffBase(base proto.GitReviewBase) string {
	switch {
	case base.Empty:
		return "empty tree"
	case base.Short != "":
		return base.Short + " (" + cmp.Or(base.Ref, "HEAD") + ")"
	case base.Hash != "":
		return clip(base.Hash, 12) + " (HEAD)"
	default:
		return "HEAD"
	}
}

func renderHandoffSnapshot(data prompts.TodoContextHandoff) string {
	var rendered string
	for _, level := range todoHandoffRenderLevels {
		part := data
		part.Request = clip(data.Request, level.requestCap)
		part.Decisions = tailSlice(data.Decisions, level.decisionCap)
		part.Files = tailSlice(data.Files, level.fileCap)
		part.Commands = tailSlice(data.Commands, level.cmdCap)
		part.Failed = tailSlice(data.Failed, level.cmdCap)
		part.RecentTurns = clipTurns(tailSlice(data.RecentTurns, level.turnCount), level.turnCap)
		part.DiffFiles = tailSlice(data.DiffFiles, level.diffFileCap)
		part.DiffTruncated = data.DiffTruncated || len(part.DiffFiles) < len(data.DiffFiles)
		rendered = prompts.RenderTodoContextHandoff(part)
		if utf8.RuneCountInString(rendered) <= todoHandoffMaxRunes {
			return rendered
		}
	}
	const marker = "\n[truncated]\n== End of to-do context handoff; the task prompt follows =="
	return textfmt.Cut(rendered, todoHandoffMaxRunes-utf8.RuneCountInString(marker)) + marker
}

func tailSlice[T any](s []T, maxLen int) []T {
	if len(s) <= maxLen {
		return s
	}
	return s[len(s)-maxLen:]
}

func clipTurns(turns []prompts.TodoContextTurn, maxRunes int) []prompts.TodoContextTurn {
	out := make([]prompts.TodoContextTurn, 0, len(turns))
	for _, t := range turns {
		out = append(out, prompts.TodoContextTurn{Speaker: t.Speaker, Text: clip(t.Text, maxRunes)})
	}
	return out
}

func extractTodoHandoffTranscript(items []proto.Item) (files, commands, failed []string, turns []prompts.TodoContextTurn) {
	fileSeen := map[string]bool{}
	cmdIdx := map[string]int{}
	fileTools := map[string]bool{
		"Edit": true, "Write": true, "MultiEdit": true, "NotebookEdit": true,
		"apply_patch": true, "str_replace_editor": true,
	}
	cmdTools := map[string]bool{
		"Bash": true, "shell": true, "exec_command": true, "local_shell": true,
	}
	for _, it := range items {
		switch {
		case it.Role == "user" && it.Kind == proto.KindText:
			txt := strings.TrimSpace(cleanTodoHandoffText(transcript.StripInjected(it.Text)))
			if txt == "" {
				continue
			}
			speaker := "user"
			if it.From != "" {
				speaker = "agent:" + clip(oneLine(it.From), 40)
			} else if prompts.ParseInjected(it.Text) != nil {
				speaker = "persona"
			}
			turns = append(turns, prompts.TodoContextTurn{Speaker: speaker, Text: txt})
		case it.Role == "assistant" && it.Kind == proto.KindText:
			txt := strings.TrimSpace(cleanTodoHandoffText(it.Text))
			if txt == "" {
				continue
			}
			turns = append(turns, prompts.TodoContextTurn{Speaker: "assistant", Text: txt})
		case it.Role == "assistant" && it.Kind == proto.KindToolUse && (fileTools[it.ToolName] || cmdTools[it.ToolName]):
			var input map[string]any
			if json.Unmarshal(it.ToolInput, &input) != nil {
				continue
			}
			if fileTools[it.ToolName] {
				for _, key := range []string{"file_path", "path", "notebook_path"} {
					if p, _ := input[key].(string); p != "" && !fileSeen[p] {
						fileSeen[p] = true
						files = append(files, clip(oneLine(p), 200))
					}
				}
				if it.ToolName == "apply_patch" {
					for _, key := range slices.Sorted(maps.Keys(input)) {
						if s, ok := input[key].(string); ok {
							for _, m := range todoHandoffPatchRe.FindAllStringSubmatch(s, -1) {
								p := strings.TrimSpace(m[1])
								if p != "" && !fileSeen[p] {
									fileSeen[p] = true
									files = append(files, clip(oneLine(p), 200))
								}
							}
						}
					}
				}
			} else if cmdTools[it.ToolName] {
				cmd := extractCommandInput(input)
				if cmd == "" {
					continue
				}
				if it.ToolUseID != "" {
					cmdIdx[it.ToolUseID] = len(commands)
				}
				commands = append(commands, clip(oneLine(cmd), 140))
			}
		case it.Kind == proto.KindToolResult && it.ToolUseID != "":
			idx, ok := cmdIdx[it.ToolUseID]
			if !ok {
				continue
			}
			isErr := it.IsError || (it.Outcome != nil && it.Outcome.Status == proto.OutcomeFailed)
			exitCode := 0
			hasExit := false
			if it.Outcome != nil && it.Outcome.ExitCode != nil {
				exitCode, hasExit = *it.Outcome.ExitCode, true
				if exitCode != 0 {
					isErr = true
				}
			} else if m := todoHandoffExitRe.FindStringSubmatch(it.Text); m != nil {
				if n, err := strconv.Atoi(m[1]); err == nil {
					exitCode, hasExit = n, true
					if n != 0 {
						isErr = true
					}
				}
			}
			if hasExit {
				commands[idx] = fmt.Sprintf("%s (exit %d)", commands[idx], exitCode)
			} else if isErr {
				commands[idx] += " (failed)"
			}
			if isErr {
				if m := todoHandoffFailRe.FindStringSubmatch(it.Text); m != nil {
					failed = append(failed, clip(oneLine(commands[idx]+" -> FAIL "+m[1]), 180))
				} else {
					failed = append(failed, commands[idx])
				}
			}
		}
	}
	return files, commands, failed, turns
}

func cleanTodoHandoffText(s string) string {
	if strings.Contains(s, "<system-reminder") {
		s = todoHandoffReminderRe.ReplaceAllString(s, "")
	}
	if strings.Contains(s, ";base64,") {
		s = todoHandoffDataURIRe.ReplaceAllString(s, "[image]")
	}
	var b bytes.Buffer
	for _, line := range strings.Split(s, "\n") {
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(strings.TrimRight(line, " \t\r"))
	}
	return strings.TrimSpace(b.String())
}

func extractCommandInput(input map[string]any) string {
	for _, key := range []string{"command", "cmd"} {
		switch v := input[key].(type) {
		case string:
			return v
		case []any:
			var argv []string
			for _, a := range v {
				if s, ok := a.(string); ok {
					argv = append(argv, s)
				}
			}
			if len(argv) == 3 && (argv[1] == "-lc" || argv[1] == "-c") {
				return argv[2]
			}
			return strings.Join(argv, " ")
		}
	}
	return ""
}
