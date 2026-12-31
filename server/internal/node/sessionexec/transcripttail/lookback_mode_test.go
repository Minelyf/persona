package transcripttail

import (
	"bytes"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/transcript"
	"pgregory.net/rapid"
)

type countingReaderAt struct {
	r     io.ReaderAt
	bytes atomic.Int64
	reads atomic.Int64
}

func (c *countingReaderAt) ReadAt(p []byte, off int64) (int, error) {
	n, err := c.r.ReadAt(p, off)
	c.bytes.Add(int64(n))
	c.reads.Add(1)
	return n, err
}

// referenceLookBack is the original doubling-suffix full-parse lookBack
// implementation kept in tests to prove 100% equivalence on every edge case.
func referenceLookBack(f io.ReaderAt, end int64, from transcript.Meta, words, exchange, turn, mode bool) QuickMeta {
	if f == nil || end <= 0 {
		return QuickMeta{}
	}
	var b QuickMeta
	for chunk := int64(Window); end > 0; chunk = min(chunk*2, Reach) {
		start := max(end-chunk, 0)
		buf := make([]byte, end-start)
		if n, err := f.ReadAt(buf, start); err != nil && n < len(buf) {
			break
		}
		lines := bytes.Split(buf, []byte("\n"))
		if start > 0 && len(lines) > 0 {
			lines = lines[1:]
		} else if start == 0 && len(lines) > 0 {
			lines[0] = bytes.TrimPrefix(lines[0], utf8BOM)
		}
		tm := from
		for _, line := range lines {
			if len(line) > 0 {
				Line(line, &tm, nil)
			}
		}
		b = QuickMeta{LastText: tm.LastText, LastTextAt: tm.LastTextAt, Activity: tm.LastActivity, LastPromptAt: tm.LastPromptAt,
			ClaudeTurn: tm.TurnOpen, TurnClosed: tm.TurnClosed, CodexClosedTurnID: tm.CodexClosedTurnID, QuietEnd: tm.QuietEnd,
			Mode: tm.PermissionMode, ModeAt: tm.ModeAt, Sandbox: tm.CodexSandbox}
		if (!words || b.LastText != "") && (!exchange || !b.Activity.IsZero()) && (!turn || b.ClaudeTurn || b.TurnClosed) &&
			(!mode || b.Mode != "") || start == 0 || chunk == Reach {
			break
		}
	}
	return b
}

// referenceFullScan parses all complete lines in [max(end-Reach, 0), end) in
// forward order with Line — the exact semantics over the full Reach window
// without any chunk-boundary truncation artifact.
func referenceFullScan(f io.ReaderAt, end int64, from transcript.Meta) QuickMeta {
	if f == nil || end <= 0 {
		return QuickMeta{}
	}
	start := max(end-Reach, 0)
	buf := make([]byte, end-start)
	if n, err := f.ReadAt(buf, start); err != nil && n < len(buf) {
		return QuickMeta{}
	}
	lines := bytes.Split(buf, []byte("\n"))
	if start > 0 && len(lines) > 0 {
		lines = lines[1:]
	} else if start == 0 && len(lines) > 0 {
		lines[0] = bytes.TrimPrefix(lines[0], utf8BOM)
	}
	tm := from
	for _, line := range lines {
		if len(line) > 0 {
			Line(line, &tm, nil)
		}
	}
	return QuickMeta{LastText: tm.LastText, LastTextAt: tm.LastTextAt, Activity: tm.LastActivity, LastPromptAt: tm.LastPromptAt,
		ClaudeTurn: tm.TurnOpen, TurnClosed: tm.TurnClosed, CodexClosedTurnID: tm.CodexClosedTurnID, QuietEnd: tm.QuietEnd,
		Mode: tm.PermissionMode, ModeAt: tm.ModeAt, Sandbox: tm.CodexSandbox}
}

func assertQuickMetaModeEquivalent(t *testing.T, label string, got, want QuickMeta, modeOnly bool) {
	t.Helper()
	if got.Mode != want.Mode || !got.ModeAt.Equal(want.ModeAt) || !got.LastPromptAt.Equal(want.LastPromptAt) {
		t.Fatalf("%s: mode=(%q, %v) lastPrompt=%v, want (%q, %v) lastPrompt=%v", label, got.Mode, got.ModeAt, got.LastPromptAt, want.Mode, want.ModeAt, want.LastPromptAt)
	}
	if modeOnly {
		return
	}
	if got.LastText != want.LastText || !got.LastTextAt.Equal(want.LastTextAt) ||
		!got.Activity.Equal(want.Activity) ||
		got.ClaudeTurn != want.ClaudeTurn || got.TurnClosed != want.TurnClosed ||
		got.CodexClosedTurnID != want.CodexClosedTurnID || got.QuietEnd != want.QuietEnd ||
		got.Sandbox != want.Sandbox {
		t.Fatalf("%s: got %+v, want %+v", label, got, want)
	}
}

func buildToolPaddingLines(startAt time.Time, count, payloadBytes int) []string {
	lines := make([]string, 0, count*2)
	payload := strings.Repeat("x", payloadBytes)
	for i := range count {
		t1 := startAt.Add(time.Duration(i*2+1) * time.Second)
		t2 := startAt.Add(time.Duration(i*2+2) * time.Second)
		lines = append(lines,
			fmt.Sprintf(`{"type":"assistant","uuid":"pa%d","timestamp":%q,"message":{"id":"pm%d","role":"assistant","content":[{"type":"tool_use","id":"pt%d","name":"Read","input":{"file_path":"/src/f%d.go"}}]}}`, i, t1.Format(time.RFC3339), i, i, i),
			fmt.Sprintf(`{"type":"user","uuid":"pr%d","timestamp":%q,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"pt%d","content":"%s"}]}}`, i, t2.Format(time.RFC3339), i, payload),
		)
	}
	return lines
}

func TestLookBackModeEdgeCasesAndReferenceEquivalence(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	t1 := t0.Add(10 * time.Second)
	t2 := t0.Add(20 * time.Second)
	t3 := t0.Add(30 * time.Second)

	cases := []struct {
		name      string
		raw       string
		endOffset int64 // 0 means len(raw)
		wantMode  string
		wantAt    time.Time
	}{
		{
			name: "bom on first line with permissionMode",
			raw: "\xef\xbb\xbf" +
				`{"type":"user","uuid":"u1","timestamp":"2026-12-01T10:00:00Z","permissionMode":"plan","message":{"role":"user","content":"start"}}` + "\n" +
				strings.Join(buildToolPaddingLines(t1, 10, 64<<10), "\n") + "\n",
			wantMode: "plan",
			wantAt:   t0,
		},
		{
			name: "long user line split across multiple Window blocks",
			raw: `{"type":"user","uuid":"u1","timestamp":"2026-12-01T10:00:00Z","permissionMode":"plan","message":{"role":"user","content":"first"}}` + "\n" +
				`{"type":"user","uuid":"u2","timestamp":"2026-12-01T10:00:10Z","message":{"role":"user","content":"` + strings.Repeat("p", Window+80<<10) + `"},"permissionMode":"acceptEdits"}` + "\n" +
				strings.Join(buildToolPaddingLines(t2, 8, 64<<10), "\n") + "\n",
			wantMode: "acceptEdits",
			wantAt:   t1,
		},
		{
			name: "nested spoofed permissionMode and sidechain skipped in favor of earlier real mode",
			raw: `{"type":"user","uuid":"u1","timestamp":"2026-12-01T10:00:00Z","permissionMode":"default","message":{"role":"user","content":"real"}}` + "\n" +
				strings.Join(buildToolPaddingLines(t1, 8, 64<<10), "\n") + "\n" +
				`{"type":"user","isSidechain":true,"uuid":"sc1","timestamp":"2026-12-01T10:00:20Z","permissionMode":"bypassPermissions","message":{"role":"user","content":"sidechain"}}` + "\n" +
				`{"type":"user","uuid":"sp1","timestamp":"2026-12-01T10:00:30Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"quoted \"permissionMode\":\"bypassPermissions\" {\"permissionMode\":\"bypassPermissions\"}"}]},"toolUseResult":{"stdout":"{\"permissionMode\":\"bypassPermissions\"}"}}` + "\n" +
				`{"type":"assistant","uuid":"a1","timestamp":"2026-12-01T10:00:31Z","permissionMode":"bypassPermissions","message":{"role":"assistant","content":[{"type":"text","text":"ignored on assistant"}]}}` + "\n",
			wantMode: "default",
			wantAt:   t0,
		},
		{
			name: "timestamp-less permission-mode inherits timestamp from earlier block",
			raw: `{"type":"assistant","uuid":"a0","timestamp":"2026-12-01T10:00:10Z","message":{"role":"assistant","content":[{"type":"text","text":"earlier dated line"}]}}` + "\n" +
				`{"type":"system","subtype":"async_hook_response","content":"` + strings.Repeat("h", Window+32<<10) + `"}` + "\n" +
				`{"type":"permission-mode","permissionMode":"bypassPermissions","sessionId":"s1"}` + "\n" +
				`{"type":"system","subtype":"async_hook_response","timestamp":"2026-12-01T10:00:30Z","content":"` + strings.Repeat("z", Window+32<<10) + `"}` + "\n",
			wantMode: "bypassPermissions",
			wantAt:   t1,
		},
		{
			name: "timestamp-less permission-mode skips large >8KiB user line timestamp like Line does",
			raw: `{"type":"assistant","uuid":"a0","timestamp":"2026-12-01T10:00:10Z","message":{"role":"assistant","content":[{"type":"text","text":"dated"}]}}` + "\n" +
				`{"type":"user","uuid":"u_big","timestamp":"2026-12-01T10:00:20Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"` + strings.Repeat("b", 16<<10) + `"}]}}` + "\n" +
				`{"type":"permission-mode","permissionMode":"plan","sessionId":"s1"}` + "\n" +
				strings.Join(buildToolPaddingLines(t3, 7, 64<<10), "\n") + "\n",
			wantMode: "plan",
			wantAt:   t1,
		},
		{
			name: "timestamp-less permission-mode with no preceding timestamp leaves ModeAt zero",
			raw: `{"type":"system","subtype":"async_hook_response","content":"` + strings.Repeat("n", Window+16<<10) + `"}` + "\n" +
				`{"type":"permission-mode","permissionMode":"acceptEdits","sessionId":"s1"}` + "\n" +
				`{"type":"system","subtype":"async_hook_response","content":"` + strings.Repeat("m", Window+16<<10) + `"}` + "\n",
			wantMode: "acceptEdits",
			wantAt:   time.Time{},
		},
		{
			name: "timestamp-less permission-mode with sidechain timestamp before it still matches ParseLine Updated",
			raw: `{"type":"user","isSidechain":true,"uuid":"sc1","timestamp":"2026-12-01T10:00:20Z","message":{"role":"user","content":"sc"}}` + "\n" +
				`{"type":"permission-mode","permissionMode":"dontAsk","sessionId":"s1"}` + "\n" +
				strings.Join(buildToolPaddingLines(t3, 7, 64<<10), "\n") + "\n",
			wantMode: "dontAsk",
			wantAt:   t2,
		},
		{
			name: "mode line truncated across Reach boundary is dropped identically to full lookBack",
			raw: `{"type":"user","uuid":"u1","timestamp":"2026-12-01T10:00:00Z","permissionMode":"plan","message":{"role":"user","content":"` + strings.Repeat("a", 64<<10) + `"}}` + "\n" +
				strings.Join(buildToolPaddingLines(t1, 130, 64<<10), "\n") + "\n",
			wantMode: "",
			wantAt:   time.Time{},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			end := tc.endOffset
			if end == 0 {
				end = int64(len(tc.raw))
			}
			r := strings.NewReader(tc.raw)
			got := lookBack(r, end, transcript.Meta{}, false, false, false, true)
			wantFull := referenceFullScan(r, end, transcript.Meta{})
			assertQuickMetaModeEquivalent(t, "mode-only vs full scan", got, wantFull, true)
			if got.Mode != tc.wantMode || !got.ModeAt.Equal(tc.wantAt) {
				t.Fatalf("got (%q, %v), want (%q, %v)", got.Mode, got.ModeAt, tc.wantMode, tc.wantAt)
			}
		})
	}
}

func TestLookBackMixedHandoffMatchesReference(t *testing.T) {
	t0 := time.Date(2026, 12, 2, 8, 0, 0, 0, time.UTC)
	tReply := t0.Add(2 * time.Minute)
	tEnd := tReply.Add(time.Second)

	// Mode is ~2.5 MiB back (outside first Window chunk), while words/exchange/turn
	// are satisfied inside the first Window chunk before end.
	var lines []string
	lines = append(lines,
		`{"type":"user","uuid":"u1","timestamp":"2026-12-02T08:00:00Z","permissionMode":"acceptEdits","message":{"role":"user","content":"big job"}}`,
	)
	lines = append(lines, buildToolPaddingLines(t0.Add(time.Second), 40, 64<<10)...) // ~2.56 MiB
	lines = append(lines,
		fmt.Sprintf(`{"type":"assistant","uuid":"a_end","timestamp":%q,"message":{"id":"m_end","role":"assistant","content":[{"type":"text","text":"All done."}]}}`, tReply.Format(time.RFC3339)),
		fmt.Sprintf(`{"type":"system","subtype":"turn_duration","uuid":"d_end","parentUuid":"a_end","timestamp":%q,"durationMs":120000}`, tEnd.Format(time.RFC3339)),
	)
	raw := strings.Join(lines, "\n") + "\n"
	end := int64(len(raw))

	for _, flags := range []struct {
		name                        string
		words, exchange, turn, mode bool
	}{
		{"mode only", false, false, false, true},
		{"words+mode", true, false, false, true},
		{"turn+mode", false, false, true, true},
		{"words+exchange+turn+mode", true, true, true, true},
	} {
		t.Run(flags.name, func(t *testing.T) {
			cr := &countingReaderAt{r: strings.NewReader(raw)}
			refCR := &countingReaderAt{r: strings.NewReader(raw)}

			got := lookBack(cr, end, transcript.Meta{}, flags.words, flags.exchange, flags.turn, flags.mode)
			want := referenceLookBack(refCR, end, transcript.Meta{}, flags.words, flags.exchange, flags.turn, flags.mode)

			assertQuickMetaModeEquivalent(t, flags.name, got, want, !flags.words && !flags.exchange && !flags.turn)
			if got.Mode != "acceptEdits" || !got.ModeAt.Equal(t0) {
				t.Fatalf("%s: mode=(%q, %v), want (acceptEdits, %v)", flags.name, got.Mode, got.ModeAt, t0)
			}
			// Non-overlapping scan should read strictly less than the doubling suffix reader.
			if cr.bytes.Load() >= refCR.bytes.Load() {
				t.Fatalf("%s: expected fewer bytes read than doubling reference: got=%d ref=%d", flags.name, cr.bytes.Load(), refCR.bytes.Load())
			}
		})
	}
}

func TestLookBackMixedHandoffIncludesLineSplitAtChunkStart(t *testing.T) {
	// Place the permissionMode line so that the first Window chunk's start falls
	// right in the middle of that permissionMode line. The doubling reference reads
	// it whole in the next chunk; our handoff to lookBackMode(f, firstWhole, floor)
	// must also read it whole (never drop it at the boundary).
	t0 := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Minute)
	t2 := t1.Add(time.Second)

	modeLine := `{"type":"user","uuid":"u1","timestamp":"2026-12-03T09:00:00Z","permissionMode":"plan","message":{"role":"user","content":"` + strings.Repeat("q", 20<<10) + `"}}`
	tailReply := fmt.Sprintf(`{"type":"assistant","uuid":"a1","timestamp":%q,"message":{"id":"m1","role":"assistant","content":[{"type":"text","text":"Done"}]}}`, t1.Format(time.RFC3339))
	tailClose := fmt.Sprintf(`{"type":"system","subtype":"turn_duration","uuid":"d1","parentUuid":"a1","timestamp":%q,"durationMs":60000}`, t2.Format(time.RFC3339))
	// Pad between modeLine and tailReply so that (end - Window) cuts right through modeLine.
	padLen := Window - len(tailReply) - len(tailClose) - len(modeLine)/2 - 120
	padLine := `{"type":"system","subtype":"async_hook_response","content":"` + strings.Repeat("p", padLen) + `"}`
	prefix := `{"type":"system","subtype":"async_hook_response","content":"` + strings.Repeat("k", 32<<10) + `"}`

	raw := strings.Join([]string{prefix, modeLine, padLine, tailReply, tailClose}, "\n") + "\n"
	end := int64(len(raw))
	start := end - Window
	modeStart := int64(len(prefix) + 1)
	modeEnd := modeStart + int64(len(modeLine))
	if !(modeStart < start && start < modeEnd) {
		t.Fatalf("test setup failed: start=%d not inside modeLine [%d, %d)", start, modeStart, modeEnd)
	}

	r := strings.NewReader(raw)
	got := lookBack(r, end, transcript.Meta{}, true, true, true, true)
	want := referenceLookBack(r, end, transcript.Meta{}, true, true, true, true)
	assertQuickMetaModeEquivalent(t, "split modeLine at first chunk boundary", got, want, false)
	if got.Mode != "plan" || !got.ModeAt.Equal(t0) {
		t.Fatalf("got mode=(%q, %v), want (plan, %v)", got.Mode, got.ModeAt, t0)
	}
}

func TestLookBackMixedHandoffTimestampLessModeAcrossChunkBoundary(t *testing.T) {
	// Ensure that when the permission-mode line is split at chunk start and has no
	// timestamp of its own, it inherits the preceding line's timestamp cleanly.
	t0 := time.Date(2026, 12, 3, 11, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Minute)

	datedLine := `{"type":"assistant","uuid":"a0","timestamp":"2026-12-03T11:00:00Z","message":{"role":"assistant","content":[{"type":"text","text":"earlier"}]}}`
	modeLine := `{"type":"permission-mode","permissionMode":"bypassPermissions","sessionId":"` + strings.Repeat("s", 10<<10) + `"}`
	tailReply := fmt.Sprintf(`{"type":"assistant","uuid":"a1","timestamp":%q,"message":{"id":"m1","role":"assistant","content":[{"type":"text","text":"Finished"}]}}`, t1.Format(time.RFC3339))
	tailClose := fmt.Sprintf(`{"type":"system","subtype":"turn_duration","uuid":"d1","parentUuid":"a1","timestamp":%q,"durationMs":60000}`, t1.Add(time.Second).Format(time.RFC3339))
	padLen := Window - len(tailReply) - len(tailClose) - len(modeLine)/2 - 120
	padLine := `{"type":"system","subtype":"async_hook_response","content":"` + strings.Repeat("p", padLen) + `"}`

	raw := strings.Join([]string{datedLine, modeLine, padLine, tailReply, tailClose}, "\n") + "\n"
	end := int64(len(raw))

	r := strings.NewReader(raw)
	got := lookBack(r, end, transcript.Meta{}, true, true, true, true)
	want := referenceLookBack(r, end, transcript.Meta{}, true, true, true, true)
	assertQuickMetaModeEquivalent(t, "split timestamp-less permission-mode", got, want, false)
	if got.Mode != "bypassPermissions" || !got.ModeAt.Equal(t0) {
		t.Fatalf("got mode=(%q, %v), want (bypassPermissions, %v)", got.Mode, got.ModeAt, t0)
	}
}

func TestLookBackModeEndToEndReadQuickMeta(t *testing.T) {
	// End-to-end ReadQuickMeta: tail has assistant text, activity, and turn close,
	// missing only permissionMode which sits ~2 MiB earlier.
	path := filepath.Join(t.TempDir(), "long-turn.jsonl")
	t0 := time.Date(2026, 12, 4, 14, 0, 0, 0, time.UTC)
	lines := []string{
		`{"type":"user","uuid":"u1","timestamp":"2026-12-04T14:00:00Z","cwd":"/work","permissionMode":"plan","message":{"role":"user","content":"first"}}`,
		`{"type":"assistant","uuid":"a1","parentUuid":"u1","timestamp":"2026-12-04T14:00:05Z","message":{"id":"m1","role":"assistant","content":[{"type":"text","text":"ok"}]}}`,
		`{"type":"system","subtype":"turn_duration","uuid":"d1","parentUuid":"a1","timestamp":"2026-12-04T14:00:06Z","durationMs":5000}`,
		`{"type":"user","uuid":"u2","parentUuid":"d1","timestamp":"2026-12-04T14:01:00Z","cwd":"/work","permissionMode":"acceptEdits","message":{"role":"user","content":"second"}}`,
	}
	lines = append(lines, buildToolPaddingLines(t0.Add(61*time.Second), 36, 64<<10)...) // ~2.3 MiB
	tReply := t0.Add(10 * time.Minute)
	tClose := tReply.Add(time.Second)
	lines = append(lines,
		fmt.Sprintf(`{"type":"assistant","uuid":"a_final","timestamp":%q,"message":{"id":"m_final","role":"assistant","content":[{"type":"text","text":"Final reply."}]}}`, tReply.Format(time.RFC3339)),
		fmt.Sprintf(`{"type":"system","subtype":"turn_duration","uuid":"d_final","parentUuid":"a_final","timestamp":%q,"durationMs":540000}`, tClose.Format(time.RFC3339)),
	)
	st := writeTailLines(t, path, lines)
	m := ReadQuickMeta(path, st)
	if m.Mode != "acceptEdits" || !m.ModeAt.Equal(t0.Add(time.Minute)) {
		t.Fatalf("ReadQuickMeta mode=(%q, %v), want (acceptEdits, %v)", m.Mode, m.ModeAt, t0.Add(time.Minute))
	}
	if m.LastText != "Final reply." || !m.TurnClosed || m.ClaudeTurn {
		t.Fatalf("ReadQuickMeta tail fields unexpected: lastText=%q closed=%v open=%v", m.LastText, m.TurnClosed, m.ClaudeTurn)
	}
}

func TestLookBackModeReadAmplificationDropsSignificantly(t *testing.T) {
	t0 := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	lines := []string{
		`{"type":"user","uuid":"u1","timestamp":"2026-12-05T10:00:00Z","permissionMode":"bypassPermissions","message":{"role":"user","content":"run"}}`,
	}
	// ~4 MiB of tool results after the prompt so doubling reads 384K+768K+1.5M+3M+6M ≈ 11.6 MiB,
	// while non-overlapping reverse scan reads ~4 MiB once.
	lines = append(lines, buildToolPaddingLines(t0.Add(time.Second), 64, 64<<10)...)
	raw := strings.Join(lines, "\n") + "\n"
	end := int64(len(raw))

	opt := &countingReaderAt{r: strings.NewReader(raw)}
	ref := &countingReaderAt{r: strings.NewReader(raw)}

	got := lookBack(opt, end, transcript.Meta{}, false, false, false, true)
	want := referenceLookBack(ref, end, transcript.Meta{}, false, false, false, true)
	assertQuickMetaModeEquivalent(t, "4 MiB mode-only", got, want, true)
	if opt.bytes.Load()*2 >= ref.bytes.Load() {
		t.Fatalf("expected >2x fewer bytes read: opt=%d ref=%d", opt.bytes.Load(), ref.bytes.Load())
	}
}

func TestRapidLookBackModeMatchesFullScan(t *testing.T) {
	modes := []string{"default", "plan", "acceptEdits", "bypassPermissions", "dontAsk"}
	base := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)

	rapid.Check(t, func(rt *rapid.T) {
		nLines := rapid.IntRange(1, 24).Draw(rt, "nLines")
		useBOM := rapid.Bool().Draw(rt, "useBOM")
		var lines []string
		cur := base
		for i := range nLines {
			cur = cur.Add(time.Second)
			ts := cur.Format(time.RFC3339)
			kind := rapid.IntRange(0, 7).Draw(rt, fmt.Sprintf("kind_%d", i))
			padLen := rapid.SampledFrom([]int{0, 64, 16 << 10, 128 << 10}).Draw(rt, fmt.Sprintf("pad_%d", i))
			pad := strings.Repeat("p", padLen)
			switch kind {
			case 0: // regular user prompt with mode
				m := rapid.SampledFrom(modes).Draw(rt, fmt.Sprintf("mode_%d", i))
				lines = append(lines, fmt.Sprintf(`{"type":"user","uuid":"u%d","timestamp":%q,"permissionMode":%q,"message":{"role":"user","content":"hi %s"}}`, i, ts, m, pad))
			case 1: // permission-mode line with timestamp
				m := rapid.SampledFrom(modes).Draw(rt, fmt.Sprintf("pmode_%d", i))
				lines = append(lines, fmt.Sprintf(`{"type":"permission-mode","timestamp":%q,"permissionMode":%q,"sessionId":"s1"}`, ts, m))
			case 2: // permission-mode line without timestamp
				m := rapid.SampledFrom(modes).Draw(rt, fmt.Sprintf("pmode_nots_%d", i))
				lines = append(lines, fmt.Sprintf(`{"type":"permission-mode","permissionMode":%q,"sessionId":"s1"}`, m))
			case 3: // sidechain user line with mode (must be ignored for mode)
				m := rapid.SampledFrom(modes).Draw(rt, fmt.Sprintf("scmode_%d", i))
				lines = append(lines, fmt.Sprintf(`{"type":"user","isSidechain":true,"uuid":"sc%d","timestamp":%q,"permissionMode":%q,"message":{"role":"user","content":"sc %s"}}`, i, ts, m, pad))
			case 4: // tool_result with spoofed nested permissionMode
				lines = append(lines, fmt.Sprintf(`{"type":"user","uuid":"tr%d","timestamp":%q,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t%d","content":"%s \"permissionMode\":\"bypassPermissions\""}]}}`, i, ts, i, pad))
			case 5: // assistant text
				lines = append(lines, fmt.Sprintf(`{"type":"assistant","uuid":"a%d","timestamp":%q,"message":{"id":"m%d","role":"assistant","content":[{"type":"text","text":"ok %s"}]}}`, i, ts, i, pad))
			case 6: // system line without timestamp
				lines = append(lines, fmt.Sprintf(`{"type":"system","subtype":"async_hook_response","content":"%s"}`, pad))
			case 7: // user prompt without mode
				lines = append(lines, fmt.Sprintf(`{"type":"user","uuid":"un%d","timestamp":%q,"message":{"role":"user","content":"plain %s"}}`, i, ts, pad))
			}
		}
		raw := strings.Join(lines, "\n") + "\n"
		if useBOM {
			raw = "\xef\xbb\xbf" + raw
		}
		end := int64(len(raw))
		r := strings.NewReader(raw)
		got := lookBack(r, end, transcript.Meta{}, false, false, false, true)
		want := referenceFullScan(r, end, transcript.Meta{})
		if got.Mode != want.Mode || !got.ModeAt.Equal(want.ModeAt) {
			rt.Fatalf("mode mismatch: got=(%q,%v) want=(%q,%v)", got.Mode, got.ModeAt, want.Mode, want.ModeAt)
		}
		// When a mode line is found before reaching an older user prompt (e.g. a
		// permission-mode event followed a prompt), lookBackMode stops at the mode
		// line just like doubling stops at the first chunk containing mode. Check
		// that whenever got.LastPromptAt is non-zero it matches the latest prompt.
		if !got.LastPromptAt.IsZero() && !got.LastPromptAt.Equal(want.LastPromptAt) {
			rt.Fatalf("LastPromptAt mismatch: got=%v want=%v", got.LastPromptAt, want.LastPromptAt)
		}
	})
}

func BenchmarkLookBackModeOnly(b *testing.B) {
	t0 := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name      string
		toolPairs int
	}{
		{"1MiB_gap", 16},
		{"4MiB_gap", 64},
		{"no_mode_8MiB_reach", 140},
	} {
		var lines []string
		if tc.name != "no_mode_8MiB_reach" {
			lines = append(lines, `{"type":"user","uuid":"u1","timestamp":"2026-12-05T10:00:00Z","permissionMode":"bypassPermissions","message":{"role":"user","content":"run"}}`)
		}
		lines = append(lines, buildToolPaddingLines(t0.Add(time.Second), tc.toolPairs, 64<<10)...)
		raw := strings.Join(lines, "\n") + "\n"
		end := int64(len(raw))
		reader := strings.NewReader(raw)

		b.Run(tc.name+"/optimized", func(b *testing.B) {
			cr := &countingReaderAt{r: reader}
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				_ = lookBack(cr, end, transcript.Meta{}, false, false, false, true)
			}
			b.ReportMetric(float64(cr.bytes.Load())/float64(b.N), "read-B/op")
		})
		b.Run(tc.name+"/reference_doubling", func(b *testing.B) {
			cr := &countingReaderAt{r: reader}
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				_ = referenceLookBack(cr, end, transcript.Meta{}, false, false, false, true)
			}
			b.ReportMetric(float64(cr.bytes.Load())/float64(b.N), "read-B/op")
		})
	}
}
