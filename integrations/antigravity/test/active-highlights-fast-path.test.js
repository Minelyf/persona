import assert from 'node:assert/strict'
import { appendFileSync, closeSync, mkdirSync, mkdtempSync, openSync, readFileSync, rmSync, statSync, utimesSync, writeFileSync, writeSync } from 'node:fs'
import fsPromises from 'node:fs/promises'
import { syncBuiltinESMExports } from 'node:module'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { DatabaseSync } from 'node:sqlite'
import { test } from 'node:test'
import { fileURLToPath } from 'node:url'
import { startFakeNode } from '../../runtime-sdk/testing/fake-node.js'
import { clearItemsStateCache, releaseColdTranscriptCaches, toAgyId } from '../lib/map.js'
import {
  buildCompactNavResponse,
  extractNavItems,
  flattenNavHighlightEntry,
  projectCompactNavItems,
} from '../lib/navigation-prose.js'
import { createAgyRuntime } from '../lib/runtime.js'

const streamFake = fileURLToPath(new URL('./fake-acp-stream.mjs', import.meta.url))
const STREAM_SESSION_ID = '11111111-2222-4333-8444-555555555555'

function makeStep(index, content, extra = {}) {
  return {
    step_index: index,
    type: 'PLANNER_RESPONSE',
    source: 'MODEL',
    status: 'DONE',
    created_at: `2026-12-05T10:${String(Math.floor(index / 60) % 60).padStart(2, '0')}:${String(index % 60).padStart(2, '0')}Z`,
    content,
    ...extra,
  }
}

const line = (s) => `${JSON.stringify(s)}\n`

function writeSummaryDB(agyDir, rows) {
  const db = new DatabaseSync(join(agyDir, 'conversation_summaries.db'))
  db.exec('CREATE TABLE IF NOT EXISTS conversation_summaries (conversation_id TEXT PRIMARY KEY, status TEXT, not_fully_idle INTEGER, killed INTEGER, step_count INTEGER, title TEXT, workspace_uris TEXT, last_modified_time TEXT)')
  const stmt = db.prepare('INSERT OR REPLACE INTO conversation_summaries VALUES (?, ?, 0, 0, ?, ?, ?, ?)')
  for (const r of rows) {
    stmt.run(
      r.rawId,
      r.status || 'CASCADE_RUN_STATUS_IDLE',
      r.stepCount,
      r.title || 'Test Session',
      JSON.stringify(r.cwd ? [`file://${r.cwd}`] : []),
      r.modified || '2026-12-05T10:05:00Z',
    )
  }
  db.close()
}

function installIoMeter(t, rootDir) {
  const stats = { opens: 0, readFiles: 0, bytesRead: 0 }
  const origOpen = fsPromises.open
  const origReadFile = fsPromises.readFile
  fsPromises.open = async function (p, ...args) {
    const fh = await origOpen.call(this, p, ...args)
    if (typeof p === 'string' && p.startsWith(rootDir) && p.endsWith('.jsonl')) {
      stats.opens++
      const origRead = fh.read.bind(fh)
      fh.read = async function (...rargs) {
        const res = await origRead(...rargs)
        if (res?.bytesRead > 0) stats.bytesRead += res.bytesRead
        return res
      }
    }
    return fh
  }
  fsPromises.readFile = async function (p, ...args) {
    const out = await origReadFile.call(this, p, ...args)
    if (typeof p === 'string' && p.startsWith(rootDir) && p.endsWith('.jsonl')) {
      stats.readFiles++
      stats.bytesRead += Buffer.isBuffer(out) ? out.length : Buffer.byteLength(String(out))
    }
    return out
  }
  syncBuiltinESMExports()
  t.after(() => {
    fsPromises.open = origOpen
    fsPromises.readFile = origReadFile
    syncBuiltinESMExports()
  })
  return {
    stats,
    reset() {
      stats.opens = 0
      stats.readFiles = 0
      stats.bytesRead = 0
    },
  }
}

async function until(label, fn, timeoutMs = 10_000) {
  const deadline = Date.now() + timeoutMs
  while (Date.now() < deadline) {
    const val = await fn()
    if (val) return val
    await new Promise((r) => setTimeout(r, 15))
  }
  throw new Error(`timed out waiting for: ${label}`)
}

function makeRichBaseSteps() {
  return [
    makeStep(0, '<USER_REQUEST>\nFirst human prompt\n</USER_REQUEST>', { type: 'USER_INPUT', source: 'USER_EXPLICIT' }),
    makeStep(1, 'Checking project files', {
      type: 'PLANNER_RESPONSE',
      tool_calls: [{ name: 'run_command', args: { CommandLine: 'ls -la' } }],
    }),
    makeStep(2, 'Created At: 2026-12-05T10:00:02Z\nCompleted At: 2026-12-05T10:00:02Z\nOutput:\nREADME.md', { type: 'GENERIC' }),
    makeStep(3, 'Need user decision', {
      type: 'PLANNER_RESPONSE',
      tool_calls: [{ name: 'ask_question', args: { questions: [{ question: 'Pick A or B?', options: ['A', 'B'] }] } }],
    }),
    makeStep(4, 'Created At: 2026-12-05T10:00:04Z\nCompleted At: 2026-12-05T10:00:04Z\nOutput:\nThe user answered: A', { type: 'GENERIC' }),
    makeStep(5, 'Applied option A cleanly.'),
    makeStep(6, '<USER_REQUEST>\n<persona-context kind="supervise">{"state":"supervise","level":"user"}</persona-context>\nSupervision check\n</USER_REQUEST>', { type: 'USER_INPUT', source: 'USER_EXPLICIT' }),
    makeStep(7, '', {
      type: 'PLANNER_RESPONSE',
      tool_calls: [
        { name: 'mcp_persona_notify_user', args: { message: 'Heads up' } },
        { name: 'mcp_persona_task_review', args: { verdict: 'needs_user', user_check: true } },
      ],
    }),
    makeStep(8, 'Created At: 2026-12-05T10:00:08Z\nCompleted At: 2026-12-05T10:00:08Z\nOutput:\n{"ok":true}', { type: 'GENERIC' }),
    makeStep(9, 'Created At: 2026-12-05T10:00:09Z\nCompleted At: 2026-12-05T10:00:09Z\nOutput:\n{"background":false}', { type: 'GENERIC' }),
    makeStep(10, '', {
      type: 'PLANNER_RESPONSE',
      tool_calls: [{ name: 'mcp_persona_supervision_finish', args: { visibility: 'user' } }],
    }),
    makeStep(11, 'Created At: 2026-12-05T10:00:11Z\nCompleted At: 2026-12-05T10:00:11Z\nOutput:\n{"visibility":"user"}', { type: 'GENERIC' }),
    makeStep(12, 'Supervision completed.'),
  ]
}

async function assertFullParityMatrix(node, sid, extraIds = {}) {
  const cases = [
    { highlights: true, meta_only: true },
    { highlights: true, meta_only: false },
    { highlights: false, meta_only: true },
    { highlights: false, meta_only: false },
    { highlights: true, meta_only: true, ...extraIds },
    { highlights: true, meta_only: false, ...extraIds },
    { highlights: true, meta_only: true, before_seq: 8, ...extraIds },
    { highlights: true, meta_only: false, before_seq: 14, ...extraIds },
    { highlights: true, meta_only: true, after_seq: 5, turns: 2, ...extraIds },
    { highlights: true, meta_only: false, after_seq: 0, turns: 15, ...extraIds },
  ]
  for (const c of cases) {
    const baseReq = { session_id: sid, user_inputs: true, compact_events: true, ...c }
    const fast = await node.peer.call('session.items', baseReq)
    const full = await node.peer.call('session.items', { ...baseReq, strict_read: true })
    assert.deepEqual(fast, full, `fast path diverged from full loadItemsSnapshot for params=${JSON.stringify(c)}`)
  }
}

test('extractNavItems + flattenNavHighlightEntry + buildCompactNavResponse match single-pass across every split boundary', () => {
  const allItems = [
    { id: '1#0', seq: 1, role: 'user', kind: 'text', text: 'First prompt' },
    { id: '2#0', seq: 2, role: 'assistant', kind: 'text', text: 'First narration', narration: true },
    { id: '2#1', seq: 2, role: 'assistant', kind: 'tool_use', tool_name: 'Bash', tool_use_id: 't-bash-1' },
    { id: '3#0', seq: 3, role: 'user', kind: 'tool_result', tool_use_id: 't-bash-1', text: 'ok' },
    { id: '4#0', seq: 4, role: 'assistant', kind: 'text', text: 'Second narration replacing first', narration: true },
    { id: '4#1', seq: 4, role: 'assistant', kind: 'tool_use', tool_name: 'AskUserQuestion', tool_use_id: 't-ask-1' },
    { id: '5#0', seq: 5, role: 'user', kind: 'tool_result', tool_use_id: 't-ask-1', text: 'User chose A' },
    { id: '6#0', seq: 6, role: 'assistant', kind: 'text', text: 'Third narration replacing second', narration: true },
    { id: '7#0', seq: 7, role: 'assistant', kind: 'text', text: 'Final answer one.' },
    { id: '8#0', seq: 8, role: 'assistant', kind: 'text', text: 'Narration after final answer is ignored', narration: true },
    { id: '9#0', seq: 9, role: 'system', kind: 'notice', wake: true, text: 'Wake' },
    { id: '10#0', seq: 10, role: 'assistant', kind: 'text', text: 'Wake narration 1', narration: true },
    { id: '10#1', seq: 10, role: 'assistant', kind: 'tool_use', tool_name: 'mcp__persona__task_review', tool_use_id: 't-rev-1', tool_input: { verdict: 'needs_user', user_check: true } },
    { id: '11#0', seq: 11, role: 'user', kind: 'tool_result', tool_use_id: 't-rev-1', text: '{"ok":true}' },
    { id: '12#0', seq: 12, role: 'assistant', kind: 'text', text: 'Wake narration 2', narration: true },
  ]
  const paramSets = [
    { meta_only: true, highlights: true, pending_tool_use_ids: ['t-bash-1'], starred_item_ids: ['2#0', '6#0', '7#0'] },
    { meta_only: false, highlights: true, pending_tool_use_ids: ['t-bash-1'], starred_item_ids: ['2#0', '6#0', '7#0'] },
    { meta_only: true, highlights: false },
    { meta_only: false, highlights: false, before_seq: 9 },
    { meta_only: false, highlights: true, before_seq: 6, starred_item_ids: ['2#0'] },
  ]
  for (let split1 = 0; split1 <= allItems.length; split1++) {
    const baseExt = extractNavItems(allItems.slice(0, split1))
    const winExt = extractNavItems(allItems.slice(split1), baseExt.relevantToolUseIds, baseExt.turnAnswers)
    const twoStageNav = {
      baseEvents: baseExt.events,
      baseAnswers: baseExt.answers,
      baseRelevantToolUseIds: baseExt.relevantToolUseIds,
      baseItemSeqById: baseExt.itemSeqById,
      baseToolUseById: baseExt.toolUseById,
      baseTurnAnswers: baseExt.turnAnswers,
      baseBytes: baseExt.bytes,
      windowEvents: winExt.events,
      windowAnswers: winExt.answers,
      windowRelevantToolUseIds: winExt.relevantToolUseIds,
      windowItemSeqById: winExt.itemSeqById,
      windowToolUseById: winExt.toolUseById,
      windowReplacesPriorNarration: winExt.replacesPriorNarration,
      endTurnAnswers: winExt.turnAnswers,
      windowBytes: winExt.bytes,
      toSeq: 12,
    }
    for (const params of paramSets) {
      const expected = projectCompactNavItems(allItems, params, 'h-test', 12, false)
      const got = buildCompactNavResponse(twoStageNav, params, 'h-test', false)
      assert.deepEqual(got, expected, `2-stage mismatch at split=${split1} params=${JSON.stringify(params)}`)
    }

    // Also test 3-stage split (base + window flattened into live base + live tail) for representative cuts.
    for (let split2 = split1; split2 <= allItems.length; split2 += 3) {
      const b = extractNavItems(allItems.slice(0, split1))
      const w = extractNavItems(allItems.slice(split1, split2), b.relevantToolUseIds, b.turnAnswers)
      const flat = flattenNavHighlightEntry({
        baseEvents: b.events.slice(),
        baseAnswers: b.answers.slice(),
        baseRelevantToolUseIds: new Set(b.relevantToolUseIds),
        baseItemSeqById: new Map(b.itemSeqById),
        baseToolUseById: new Map(b.toolUseById),
        baseTurnAnswers: b.turnAnswers,
        baseBytes: b.bytes,
        windowEvents: w.events,
        windowAnswers: w.answers,
        windowRelevantToolUseIds: w.relevantToolUseIds,
        windowItemSeqById: w.itemSeqById,
        windowToolUseById: w.toolUseById,
        windowReplacesPriorNarration: w.replacesPriorNarration,
        endTurnAnswers: w.turnAnswers,
        windowBytes: w.bytes,
      })
      const live = extractNavItems(allItems.slice(split2), flat.relevantToolUseIds, flat.turnAnswers)
      const threeStageNav = {
        baseEvents: flat.events,
        baseAnswers: flat.answers,
        baseItemSeqById: flat.itemSeqById,
        baseToolUseById: flat.toolUseById,
        windowEvents: live.events,
        windowAnswers: live.answers,
        windowItemSeqById: live.itemSeqById,
        windowToolUseById: live.toolUseById,
        windowReplacesPriorNarration: live.replacesPriorNarration,
        toSeq: 12,
      }
      for (const params of paramSets) {
        const expected = projectCompactNavItems(allItems, params, 'h-test', 12, false)
        const got = buildCompactNavResponse(threeStageNav, params, 'h-test', false)
        assert.deepEqual(got, expected, `3-stage mismatch at split1=${split1} split2=${split2} params=${JSON.stringify(params)}`)
      }
    }
  }
})

test('active liveOverlay reuses carried navHighlightIndexes with 0 disk reads and exact parity across all param combinations', { timeout: 30_000 }, async (t) => {
  const home = mkdtempSync(join(tmpdir(), 'agy-live-nav-carry-'))
  t.after(() => rmSync(home, { recursive: true, force: true }))
  const agyDir = join(home, 'agy')
  const ipcDir = join(home, 'ipc')
  mkdirSync(agyDir, { recursive: true })
  mkdirSync(ipcDir, { recursive: true })
  writeFileSync(join(ipcDir, 'updates.jsonl'), '')
  writeFileSync(join(ipcDir, 'calls.jsonl'), '')

  const rawId = STREAM_SESSION_ID
  const sid = `agy-${rawId}`
  const brainDir = join(agyDir, 'brain', rawId)
  const logsDir = join(brainDir, '.system_generated', 'logs')
  mkdirSync(logsDir, { recursive: true })
  const file = join(logsDir, 'transcript_full.jsonl')
  const baseSteps = makeRichBaseSteps()
  writeFileSync(file, baseSteps.map(line).join(''))
  const past = new Date(Date.now() - 10_000)
  utimesSync(file, past, past)
  await new Promise((r) => setTimeout(r, 35))
  writeSummaryDB(agyDir, [{ rawId, stepCount: baseSteps.length, title: 'Live Nav Parity', cwd: home }])

  const node = await startFakeNode(t)
  const runtime = createAgyRuntime({
    agyBin: process.execPath,
    agyArgs: [streamFake, ipcDir, 'acp'],
    personadBin: '/missing',
    agyDir,
    home,
    socketPath: node.path,
    refreshMs: 0,
    exportPollMs: 60_000,
    coldStartGateMs: 0,
    log: () => {},
  })
  t.after(() => runtime.stop())
  runtime.start()
  await node.ready

  // Seed warm disk navHighlightIndex before starting live turn.
  const prePage = await node.peer.call('session.items', { session_id: sid, limit: 200, lazy_images: true })
  assert.equal(prePage.to_seq, baseSteps.length)
  assert.equal(runtime._debugStats().navHighlightCount, 1)
  assert.equal(runtime._debugStats().navHighlightBytes, runtime._debugStats().navHighlightActualBytes)

  const baseBash = prePage.items.find((it) => it.kind === 'tool_use' && it.tool_name === 'Bash')
  const baseReply = prePage.items.find((it) => it.role === 'assistant' && it.kind === 'text' && it.text === 'Applied option A cleanly.')
  assert.ok(baseBash && baseReply)

  // Start a live turn; startLive + beginLiveTurn must carry navHighlightIndexes immediately.
  await node.peer.call('session.send', { session_id: sid, text: 'Run active live check', client_msg_id: 'live-nav-1' })
  await until('prompt reached fake acp', () =>
    readFileSync(join(ipcDir, 'calls.jsonl'), 'utf8').includes('"method":"session/prompt"'),
  )
  assert.equal(runtime._debugStats().navHighlightCount, 1, 'navHighlightIndex must be carried into live turn')
  assert.equal(runtime._debugStats().navHighlightBytes, runtime._debugStats().navHighlightActualBytes)

  const meter = installIoMeter(t, agyDir)
  // Stage 1: right after user prompt, before any assistant updates.
  meter.reset()
  const liveInitial = await node.peer.call('session.items', {
    session_id: sid,
    user_inputs: true,
    compact_events: true,
    highlights: true,
    meta_only: true,
    pending_tool_use_ids: [baseBash.tool_use_id],
    starred_item_ids: [baseReply.id],
  })
  assert.equal(meter.stats.opens, 0, 'carried live nav must open 0 transcript files')
  assert.equal(meter.stats.readFiles, 0, 'carried live nav must read 0 transcript files')
  assert.equal(meter.stats.bytesRead, 0, 'carried live nav must read 0 disk bytes')
  assert.equal(liveInitial.user_inputs_compact, true)
  assert.ok(liveInitial.items.some((it) => it.role === 'user' && it.text === 'Run active live check' && it.client_msg_id === 'live-nav-1'))

  await assertFullParityMatrix(node, sid, {
    pending_tool_use_ids: [baseBash.tool_use_id],
    starred_item_ids: [baseReply.id],
  })

  // Stage 2: stream live narration, non-highlight Bash tool, highlight ask_question + answer, notify_user, and streaming reply.
  const pushUpdate = (obj) => appendFileSync(join(ipcDir, 'updates.jsonl'), `${JSON.stringify(obj)}\n`)
  pushUpdate({ sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: 'Investigating live issue...' } })
  pushUpdate({ sessionUpdate: 'tool_call', toolCallId: 'live-bash', title: 'run_command', rawInput: { CommandLine: 'git status' }, status: 'in_progress' })
  pushUpdate({ sessionUpdate: 'tool_call_update', toolCallId: 'live-bash', status: 'completed', rawOutput: 'clean' })
  pushUpdate({ sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: 'Need confirmation on deployment.' } })
  pushUpdate({ sessionUpdate: 'tool_call', toolCallId: 'live-ask', title: 'ask_question', rawInput: { questions: [{ question: 'Proceed?', options: ['Yes', 'No'] }] }, status: 'in_progress' })
  pushUpdate({ sessionUpdate: 'tool_call_update', toolCallId: 'live-ask', status: 'completed', rawOutput: 'The user answered: Yes' })
  pushUpdate({ sessionUpdate: 'tool_call', toolCallId: 'live-notify', title: 'mcp_persona_notify_user', rawInput: { message: 'Live heads up' }, status: 'in_progress' })
  pushUpdate({ sessionUpdate: 'tool_call_update', toolCallId: 'live-notify', status: 'completed', rawOutput: '{"ok":true}' })
  pushUpdate({ sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: 'Live deployment complete.' } })
  // ACP streams agent_message_chunk via session.delta until a thought/tool/turn-end commits it to liveSteps.
  pushUpdate({ sessionUpdate: 'agent_thought_chunk', content: { type: 'text', text: 'Verifying post-deploy checks' } })

  await until('live notify_user reflected in highlights', async () => {
    const res = await node.peer.call('session.items', {
      session_id: sid,
      user_inputs: true,
      compact_events: true,
      highlights: true,
      meta_only: false,
    })
    return res.items.some((it) => it.kind === 'tool_use' && it.tool_name === 'mcp__persona__notify_user' && it.seq > baseSteps.length) &&
      res.items.some((it) => it.role === 'assistant' && it.text === 'Live deployment complete.')
  })

  // Mid-turn disk overlap: simulate native CLI exporting part of the active turn to disk while liveOverlay is still active.
  const midExported = [
    makeStep(baseSteps.length, '<USER_REQUEST>\nRun active live check\n</USER_REQUEST>', { type: 'USER_INPUT', source: 'USER_EXPLICIT' }),
    makeStep(baseSteps.length + 1, 'Investigating live issue...', {
      type: 'PLANNER_RESPONSE',
      tool_calls: [{ name: 'run_command', args: { CommandLine: 'git status' } }],
    }),
  ]
  appendFileSync(file, midExported.map(line).join(''))
  writeSummaryDB(agyDir, [{ rawId, stepCount: baseSteps.length + midExported.length, title: 'Live Nav Parity', cwd: home, modified: '2026-12-05T10:08:00Z' }])

  const livePage = await node.peer.call('session.items', { session_id: sid, limit: 200, lazy_images: true })
  const liveBash = livePage.items.find((it) => it.kind === 'tool_use' && it.tool_name === 'Bash' && it.seq > baseSteps.length)
  assert.ok(liveBash?.tool_use_id, 'expected live Bash tool_use item')

  meter.reset()
  const liveMid = await node.peer.call('session.items', {
    session_id: sid,
    user_inputs: true,
    compact_events: true,
    highlights: true,
    meta_only: true,
    pending_tool_use_ids: [baseBash.tool_use_id, liveBash.tool_use_id],
    starred_item_ids: [baseReply.id],
  })
  assert.equal(meter.stats.opens, 0)
  assert.equal(meter.stats.readFiles, 0)
  assert.equal(meter.stats.bytesRead, 0)
  assert.equal(liveMid.items.filter((it) => it.role === 'user' && it.text === 'Run active live check').length, 1, 'overlapping disk export must not duplicate live turn user input')
  assert.ok(liveMid.items.some((it) => it.kind === 'tool_use' && it.tool_name === 'AskUserQuestion' && it.seq > baseSteps.length))
  assert.ok(liveMid.items.some((it) => it.kind === 'tool_result' && it.text?.includes('The user answered: Yes') && it.seq > baseSteps.length))
  assert.ok(liveMid.items.some((it) => it.kind === 'tool_use' && it.tool_use_id === liveBash.tool_use_id))

  await assertFullParityMatrix(node, sid, {
    pending_tool_use_ids: [baseBash.tool_use_id, liveBash.tool_use_id],
    starred_item_ids: [baseReply.id],
  })
  assert.equal(runtime._debugStats().navHighlightBytes, runtime._debugStats().navHighlightActualBytes)

  // Export rest of Turn 2 and finish turn; post-turn highlights must advance incrementally via carried diskCursor (0 full readFile).
  const restExported = [
    makeStep(baseSteps.length + 2, 'Created At: 2026-12-05T10:08:02Z\nCompleted At: 2026-12-05T10:08:02Z\nOutput:\nclean', { type: 'GENERIC' }),
    makeStep(baseSteps.length + 3, 'Live deployment complete.'),
  ]
  appendFileSync(file, restExported.map(line).join(''))
  writeSummaryDB(agyDir, [{ rawId, stepCount: baseSteps.length + midExported.length + restExported.length, title: 'Live Nav Parity', cwd: home, modified: '2026-12-05T10:09:00Z' }])
  pushUpdate({ end: true })
  await until('turn finished', () => runtime.idle())

  meter.reset()
  const postTurnFast = await node.peer.call('session.items', {
    session_id: sid,
    user_inputs: true,
    compact_events: true,
    highlights: true,
    meta_only: true,
  })
  assert.equal(meter.stats.readFiles, 0, 'post-turn advance via carried diskCursor must not trigger full file read')
  const postTurnFull = await node.peer.call('session.items', {
    session_id: sid,
    user_inputs: true,
    compact_events: true,
    highlights: true,
    meta_only: true,
    strict_read: true,
  })
  assert.deepEqual(postTurnFast, postTurnFull)
  assert.equal(postTurnFast.items.filter((it) => it.role === 'user' && it.text === 'Run active live check').length, 1)
})

test('first-turn empty base (immutablePrefix === 0) and cold live open (rememberLiveBase) maintain exact parity with 0 redundant reads', { timeout: 30_000 }, async (t) => {
  // Part A: First-turn empty base on a brand new session.
  {
    const home = mkdtempSync(join(tmpdir(), 'agy-live-nav-empty-'))
    t.after(() => rmSync(home, { recursive: true, force: true }))
    const agyDir = join(home, 'agy')
    const ipcDir = join(home, 'ipc')
    mkdirSync(agyDir, { recursive: true })
    mkdirSync(ipcDir, { recursive: true })
    writeFileSync(join(ipcDir, 'updates.jsonl'), '')
    writeFileSync(join(ipcDir, 'calls.jsonl'), '')

    const node = await startFakeNode(t)
    const runtime = createAgyRuntime({
      agyBin: process.execPath,
      agyArgs: [streamFake, ipcDir, 'acp'],
      personadBin: '/missing',
      agyDir,
      home,
      socketPath: node.path,
      refreshMs: 0,
      exportPollMs: 60_000,
      coldStartGateMs: 0,
      log: () => {},
    })
    t.after(() => runtime.stop())
    runtime.start()
    await node.ready

    const started = await node.peer.call('session.start', { cwd: home })
    const sid = started.session.session_id
    await node.peer.call('session.send', { session_id: sid, text: 'Brand new first turn', client_msg_id: 'first-1' })
    await until('prompt reached fake acp', () =>
      readFileSync(join(ipcDir, 'calls.jsonl'), 'utf8').includes('"method":"session/prompt"'),
    )
    appendFileSync(join(ipcDir, 'updates.jsonl'), `${JSON.stringify({ sessionUpdate: 'tool_call', toolCallId: 'first-ask', title: 'ask_question', rawInput: { questions: [{ question: 'Init?' }] }, status: 'in_progress' })}\n`)
    appendFileSync(join(ipcDir, 'updates.jsonl'), `${JSON.stringify({ sessionUpdate: 'tool_call_update', toolCallId: 'first-ask', status: 'completed', rawOutput: 'The user answered: Yes' })}\n`)
    appendFileSync(join(ipcDir, 'updates.jsonl'), `${JSON.stringify({ sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: 'First turn live answer.' } })}\n`)
    appendFileSync(join(ipcDir, 'updates.jsonl'), `${JSON.stringify({ sessionUpdate: 'agent_thought_chunk', content: { type: 'text', text: 'Wrapping up first turn' } })}\n`)

    await until('first turn tool visible', async () => {
      const res = await node.peer.call('session.items', {
        session_id: sid,
        user_inputs: true,
        compact_events: true,
        highlights: true,
        meta_only: false,
      })
      return res.items.some((it) => it.kind === 'tool_use' && it.tool_name === 'AskUserQuestion') &&
        res.items.some((it) => it.role === 'assistant' && it.text === 'First turn live answer.')
    })

    const meter = installIoMeter(t, agyDir)
    meter.reset()
    await assertFullParityMatrix(node, sid)
    assert.equal(meter.stats.opens, 0)
    assert.equal(meter.stats.bytesRead, 0)

    appendFileSync(join(ipcDir, 'updates.jsonl'), `${JSON.stringify({ end: true })}\n`)
    await until('first turn ended', () => runtime.idle())
  }

  // Part B: Cold live open (navHighlightIndexes NOT warm before turn starts) populates live nav base via rememberLiveBase.
  {
    const home = mkdtempSync(join(tmpdir(), 'agy-live-nav-cold-'))
    t.after(() => rmSync(home, { recursive: true, force: true }))
    const agyDir = join(home, 'agy')
    const ipcDir = join(home, 'ipc')
    mkdirSync(agyDir, { recursive: true })
    mkdirSync(ipcDir, { recursive: true })
    writeFileSync(join(ipcDir, 'updates.jsonl'), '')
    writeFileSync(join(ipcDir, 'calls.jsonl'), '')

    const rawId = STREAM_SESSION_ID
    const sid = `agy-${rawId}`
    const brainDir = join(agyDir, 'brain', rawId)
    const logsDir = join(brainDir, '.system_generated', 'logs')
    mkdirSync(logsDir, { recursive: true })
    const file = join(logsDir, 'transcript_full.jsonl')
    const baseSteps = makeRichBaseSteps()
    writeFileSync(file, baseSteps.map(line).join(''))
    const past = new Date(Date.now() - 10_000)
    utimesSync(file, past, past)
    writeSummaryDB(agyDir, [{ rawId, stepCount: baseSteps.length, title: 'Cold Live Session', cwd: home }])

    const node = await startFakeNode(t)
    const runtime = createAgyRuntime({
      agyBin: process.execPath,
      agyArgs: [streamFake, ipcDir, 'acp'],
      personadBin: '/missing',
      agyDir,
      home,
      socketPath: node.path,
      refreshMs: 0,
      exportPollMs: 60_000,
      coldStartGateMs: 0,
      log: () => {},
    })
    t.after(() => runtime.stop())
    runtime.start()
    await node.ready

    // Start live turn directly without calling session.items beforehand.
    assert.equal(runtime._debugStats().navHighlightCount, 0)
    await node.peer.call('session.send', { session_id: sid, text: 'Cold live turn prompt', client_msg_id: 'cold-1' })
    await until('cold prompt reached fake acp', () =>
      readFileSync(join(ipcDir, 'calls.jsonl'), 'utf8').includes('"method":"session/prompt"'),
    )

    // First call seeds live base via rememberLiveBase (syncTranscriptAppend or first items()).
    const first = await node.peer.call('session.items', {
      session_id: sid,
      user_inputs: true,
      compact_events: true,
      highlights: true,
      meta_only: true,
    })
    assert.equal(first.user_inputs_compact, true)
    assert.equal(runtime._debugStats().navHighlightCount, 1, 'rememberLiveBase must populate live navHighlightIndex on cold live turn')
    assert.equal(runtime._debugStats().navHighlightBytes, runtime._debugStats().navHighlightActualBytes)

    // Subsequent updates + highlights queries stay on live fast path with 0 disk I/O and full parity.
    appendFileSync(join(ipcDir, 'updates.jsonl'), `${JSON.stringify({ sessionUpdate: 'tool_call', toolCallId: 'cold-notify', title: 'mcp_persona_notify_user', rawInput: { message: 'Cold notify' }, status: 'in_progress' })}\n`)
    appendFileSync(join(ipcDir, 'updates.jsonl'), `${JSON.stringify({ sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: 'Cold live answer.' } })}\n`)
    await until('cold live updates visible', async () => {
      const res = await node.peer.call('session.items', {
        session_id: sid,
        user_inputs: true,
        compact_events: true,
        highlights: true,
        meta_only: false,
      })
      return res.items.some((it) => it.kind === 'tool_use' && it.tool_name === 'mcp__persona__notify_user' && it.seq > baseSteps.length)
    })

    const meter = installIoMeter(t, agyDir)
    meter.reset()
    await assertFullParityMatrix(node, sid)
    assert.equal(meter.stats.opens, 0)
    assert.equal(meter.stats.readFiles, 0)
    assert.equal(meter.stats.bytesRead, 0)

    appendFileSync(join(ipcDir, 'updates.jsonl'), `${JSON.stringify({ end: true })}\n`)
    await until('cold turn ended', () => runtime.idle())
  }
})

test('turn completion transition, transcript truncation/compaction, and history epoch rotation invalidate and rebuild cleanly', { timeout: 30_000 }, async (t) => {
  const home = mkdtempSync(join(tmpdir(), 'agy-live-nav-lifecycle-'))
  t.after(() => rmSync(home, { recursive: true, force: true }))
  const agyDir = join(home, 'agy')
  const ipcDir = join(home, 'ipc')
  mkdirSync(agyDir, { recursive: true })
  mkdirSync(ipcDir, { recursive: true })
  writeFileSync(join(ipcDir, 'updates.jsonl'), '')
  writeFileSync(join(ipcDir, 'calls.jsonl'), '')

  const rawId = STREAM_SESSION_ID
  const sid = `agy-${rawId}`
  const brainDir = join(agyDir, 'brain', rawId)
  const logsDir = join(brainDir, '.system_generated', 'logs')
  mkdirSync(logsDir, { recursive: true })
  const file = join(logsDir, 'transcript_full.jsonl')
  const baseSteps = makeRichBaseSteps()
  writeFileSync(file, baseSteps.map(line).join(''))
  const past = new Date(Date.now() - 10_000)
  utimesSync(file, past, past)
  await new Promise((r) => setTimeout(r, 35))
  writeSummaryDB(agyDir, [{ rawId, stepCount: baseSteps.length, title: 'Lifecycle Session', cwd: home }])

  const node = await startFakeNode(t)
  const runtime = createAgyRuntime({
    agyBin: process.execPath,
    agyArgs: [streamFake, ipcDir, 'acp'],
    personadBin: '/missing',
    agyDir,
    home,
    socketPath: node.path,
    refreshMs: 0,
    exportPollMs: 60_000,
    coldStartGateMs: 0,
    log: () => {},
  })
  t.after(() => runtime.stop())
  runtime.start()
  await node.ready

  // 1) Warm navHighlightIndex, start live turn, finish turn, and export new steps to disk.
  await node.peer.call('session.items', { session_id: sid, limit: 200, lazy_images: true })
  await node.peer.call('session.send', { session_id: sid, text: 'Turn 3 prompt', client_msg_id: 'turn-3-msg' })
  await until('turn 3 reached fake acp', () =>
    readFileSync(join(ipcDir, 'calls.jsonl'), 'utf8').includes('"method":"session/prompt"'),
  )
  appendFileSync(join(ipcDir, 'updates.jsonl'), `${JSON.stringify({ sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: 'Turn 3 final reply.' } })}\n`)
  appendFileSync(join(ipcDir, 'updates.jsonl'), `${JSON.stringify({ sessionUpdate: 'agent_thought_chunk', content: { type: 'text', text: 'Checking turn 3 completion' } })}\n`)
  await until('turn 3 live reply visible', async () => {
    const res = await node.peer.call('session.items', {
      session_id: sid,
      user_inputs: true,
      compact_events: true,
      highlights: true,
      meta_only: false,
    })
    return res.items.some((it) => it.role === 'assistant' && it.text === 'Turn 3 final reply.')
  })

  // Export completed Turn 3 steps to disk and finish ACP prompt.
  const exportedTurn3 = [
    makeStep(baseSteps.length, '<USER_REQUEST>\nTurn 3 prompt\n</USER_REQUEST>', { type: 'USER_INPUT', source: 'USER_EXPLICIT' }),
    makeStep(baseSteps.length + 1, 'Turn 3 final reply.'),
  ]
  appendFileSync(file, exportedTurn3.map(line).join(''))
  writeSummaryDB(agyDir, [{ rawId, stepCount: baseSteps.length + exportedTurn3.length, title: 'Lifecycle Session', cwd: home, modified: '2026-12-05T10:10:00Z' }])
  appendFileSync(join(ipcDir, 'updates.jsonl'), `${JSON.stringify({ end: true })}\n`)
  await until('turn 3 idle', () => runtime.idle())

  // Post-turn highlights must match full loadItemsSnapshot with no duplicate Turn 3 entries.
  const afterTurn3 = await node.peer.call('session.items', {
    session_id: sid,
    user_inputs: true,
    compact_events: true,
    highlights: true,
    meta_only: false,
  })
  const afterTurn3Full = await node.peer.call('session.items', {
    session_id: sid,
    user_inputs: true,
    compact_events: true,
    highlights: true,
    meta_only: false,
    strict_read: true,
  })
  assert.deepEqual(afterTurn3, afterTurn3Full)
  assert.equal(afterTurn3.items.filter((it) => it.role === 'user' && it.text === 'Turn 3 prompt').length, 1, 'Turn 3 prompt must not duplicate on live->disk handoff')
  assert.equal(runtime._debugStats().navHighlightBytes, runtime._debugStats().navHighlightActualBytes)

  // 2) Truncation / compaction rewrite on disk must invalidate navHighlightIndexes and rebuild cleanly.
  const compactedSteps = [
    makeStep(0, 'Compacted context summary', { type: 'CHECKPOINT' }),
    makeStep(1, '<USER_REQUEST>\nPost-compaction prompt\n</USER_REQUEST>', { type: 'USER_INPUT', source: 'USER_EXPLICIT' }),
    makeStep(2, 'Post-compaction reply.'),
  ]
  writeFileSync(file, compactedSteps.map(line).join(''))
  writeSummaryDB(agyDir, [{ rawId, stepCount: compactedSteps.length, title: 'Lifecycle Session', cwd: home, modified: '2026-12-05T10:15:00Z' }])
  releaseColdTranscriptCaches(brainDir, 0)

  const afterCompact = await node.peer.call('session.items', {
    session_id: sid,
    user_inputs: true,
    compact_events: true,
    highlights: true,
    meta_only: false,
  })
  const afterCompactFull = await node.peer.call('session.items', {
    session_id: sid,
    user_inputs: true,
    compact_events: true,
    highlights: true,
    meta_only: false,
    strict_read: true,
  })
  assert.deepEqual(afterCompact, afterCompactFull)
  assert.equal(afterCompact.items.some((it) => it.text?.includes('First human prompt')), false, 'truncated old turns must be gone after compaction')
  assert.equal(afterCompact.items.some((it) => it.text?.includes('Post-compaction prompt')), true, 'post-compaction turn must be indexed')

  // 3) History epoch rotation on a new live turn (e.g. projected step removed / new turn) must not serve stale history.
  const beforeEpoch = afterCompact.history
  await node.peer.call('session.send', { session_id: sid, text: 'Post-compaction live turn', client_msg_id: 'post-compact-1' })
  await until('post-compaction prompt sent', () =>
    readFileSync(join(ipcDir, 'calls.jsonl'), 'utf8').split('\n').filter((l) => l.includes('"method":"session/prompt"')).length >= 2,
  )
  const livePostCompact = await node.peer.call('session.items', {
    session_id: sid,
    user_inputs: true,
    compact_events: true,
    highlights: true,
    meta_only: true,
  })
  const livePostCompactFull = await node.peer.call('session.items', {
    session_id: sid,
    user_inputs: true,
    compact_events: true,
    highlights: true,
    meta_only: true,
    strict_read: true,
  })
  assert.deepEqual(livePostCompact, livePostCompactFull)
  assert.ok(livePostCompact.items.some((it) => it.role === 'user' && it.text === 'Post-compaction live turn'))
  assert.equal(livePostCompact.items.some((it) => it.text?.includes('First human prompt')), false)
  // Finish and rotate epoch by exporting a divergent step so projectedHistory rotates.
  const divergent = [
    makeStep(0, 'Compacted context summary', { type: 'CHECKPOINT' }),
    makeStep(1, '<USER_REQUEST>\nPost-compaction prompt\n</USER_REQUEST>', { type: 'USER_INPUT', source: 'USER_EXPLICIT' }),
    makeStep(2, 'Post-compaction reply.'),
    makeStep(3, '<USER_REQUEST>\nRewritten prompt after divergence\n</USER_REQUEST>', { type: 'USER_INPUT', source: 'USER_EXPLICIT' }),
    makeStep(4, 'Rewritten reply.'),
  ]
  writeFileSync(file, divergent.map(line).join(''))
  writeSummaryDB(agyDir, [{ rawId, stepCount: divergent.length, title: 'Lifecycle Session', cwd: home, modified: '2026-12-05T10:20:00Z' }])
  appendFileSync(join(ipcDir, 'updates.jsonl'), `${JSON.stringify({ end: true })}\n`)
  await until('post-compaction turn idle', () => runtime.idle())

  const afterEpochRotate = await node.peer.call('session.items', {
    session_id: sid,
    user_inputs: true,
    compact_events: true,
    highlights: true,
    meta_only: true,
  })
  const afterEpochRotateFull = await node.peer.call('session.items', {
    session_id: sid,
    user_inputs: true,
    compact_events: true,
    highlights: true,
    meta_only: true,
    strict_read: true,
  })
  assert.deepEqual(afterEpochRotate, afterEpochRotateFull)
  assert.notEqual(afterEpochRotate.history, beforeEpoch, 'divergent export must rotate history epoch')
  assert.ok(afterEpochRotate.items.some((it) => it.text?.includes('Rewritten prompt after divergence')))
})


test('large active session (>=28 MiB transcript + liveOverlay) serves highlights/meta_only via incremental fast path with 0 disk I/O and huge speedup', { timeout: 60_000 }, async (t) => {
  const home = mkdtempSync(join(tmpdir(), 'agy-live-nav-bench-'))
  t.after(() => rmSync(home, { recursive: true, force: true }))
  const agyDir = join(home, 'agy')
  const ipcDir = join(home, 'ipc')
  mkdirSync(agyDir, { recursive: true })
  mkdirSync(ipcDir, { recursive: true })
  writeFileSync(join(ipcDir, 'updates.jsonl'), '')
  writeFileSync(join(ipcDir, 'calls.jsonl'), '')

  const rawId = STREAM_SESSION_ID
  const sid = `agy-${rawId}`
  const brainDir = join(agyDir, 'brain', rawId)
  const logsDir = join(brainDir, '.system_generated', 'logs')
  mkdirSync(logsDir, { recursive: true })
  const file = join(logsDir, 'transcript_full.jsonl')

  // Build a ~30 MiB realistic multi-turn transcript (75 turns x 35 steps = 2,625+ steps).
  const payload = 'x'.repeat(26_000)
  let stepIdx = 0
  const fd = openSync(file, 'w')
  try {
    let buf = ''
    const emit = (step) => {
      buf += line(step)
      if (buf.length >= 1 << 20) {
        writeSync(fd, buf)
        buf = ''
      }
    }
    for (let turn = 0; turn < 75; turn++) {
      emit(makeStep(stepIdx++, `<USER_REQUEST>\nLarge session turn ${turn} request\n</USER_REQUEST>`, { type: 'USER_INPUT', source: 'USER_EXPLICIT' }))
      for (let round = 0; round < 16; round++) {
        emit(makeStep(stepIdx++, `Step narration ${turn}-${round}`, {
          type: 'PLANNER_RESPONSE',
          tool_calls: [{ name: 'run_command', args: { CommandLine: `echo turn-${turn}-round-${round}` } }],
        }))
        emit(makeStep(stepIdx++, `Created At: 2026-12-05T10:00:00Z\nCompleted At: 2026-12-05T10:00:01Z\nOutput:\n${payload}`, { type: 'GENERIC' }))
      }
      if (turn % 15 === 0) {
        emit(makeStep(stepIdx++, 'Check decision', {
          type: 'PLANNER_RESPONSE',
          tool_calls: [{ name: 'ask_question', args: { questions: [{ question: `Confirm turn ${turn}?`, options: ['Yes', 'No'] }] } }],
        }))
        emit(makeStep(stepIdx++, 'Created At: 2026-12-05T10:00:02Z\nCompleted At: 2026-12-05T10:00:02Z\nOutput:\nThe user answered: Yes', { type: 'GENERIC' }))
      }
      emit(makeStep(stepIdx++, `Completed turn ${turn} summary.`))
    }
    if (buf) writeSync(fd, buf)
  } finally {
    closeSync(fd)
  }
  const fileBytes = statSync(file).size
  assert.ok(fileBytes >= 28 * 1024 * 1024, `expected >=28 MiB transcript, got ${(fileBytes / (1024 * 1024)).toFixed(2)} MiB`)
  const past = new Date(Date.now() - 10_000)
  utimesSync(file, past, past)
  await new Promise((r) => setTimeout(r, 35))
  writeSummaryDB(agyDir, [{ rawId, stepCount: stepIdx, title: 'Large Active Benchmark', cwd: home }])

  const node = await startFakeNode(t)
  const runtime = createAgyRuntime({
    agyBin: process.execPath,
    agyArgs: [streamFake, ipcDir, 'acp'],
    personadBin: '/missing',
    agyDir,
    home,
    socketPath: node.path,
    refreshMs: 0,
    exportPollMs: 60_000,
    coldStartGateMs: 0,
    log: () => {},
  })
  t.after(() => runtime.stop())
  runtime.start()
  await node.ready

  // Warm disk navHighlightIndex once before starting the active live turn.
  const pre = await node.peer.call('session.items', {
    session_id: sid,
    user_inputs: true,
    compact_events: true,
    highlights: true,
    meta_only: true,
  })
  assert.equal(pre.user_inputs_compact, true)
  assert.equal(runtime._debugStats().navHighlightCount, 1)

  // Evict cold transcript and items caches before starting the active turn so turn.base.steps is a fresh
  // array not present in weakItemsCache (matching real active sessions after cache eviction / delta advance).
  // navHighlightIndexes remains warm and is carried into the live turn.
  releaseColdTranscriptCaches(brainDir, 0)
  clearItemsStateCache()

  // Start an active turn on the large session and stream several live tool steps.
  await node.peer.call('session.send', { session_id: sid, text: 'Active turn on 30MiB session', client_msg_id: 'bench-live-1' })
  await until('bench prompt reached fake acp', () =>
    readFileSync(join(ipcDir, 'calls.jsonl'), 'utf8').includes('"method":"session/prompt"'),
  )
  const pushUpdate = (obj) => appendFileSync(join(ipcDir, 'updates.jsonl'), `${JSON.stringify(obj)}\n`)
  for (let i = 0; i < 4; i++) {
    pushUpdate({ sessionUpdate: 'tool_call', toolCallId: `bench-tool-${i}`, title: 'run_command', rawInput: { CommandLine: `echo live-${i}` }, status: 'in_progress' })
    pushUpdate({ sessionUpdate: 'tool_call_update', toolCallId: `bench-tool-${i}`, status: 'completed', rawOutput: `live-out-${i}` })
  }
  pushUpdate({ sessionUpdate: 'tool_call', toolCallId: 'bench-notify', title: 'mcp_persona_notify_user', rawInput: { message: 'Large active ping' }, status: 'in_progress' })
  pushUpdate({ sessionUpdate: 'tool_call_update', toolCallId: 'bench-notify', status: 'completed', rawOutput: '{"ok":true}' })
  pushUpdate({ sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: 'Large active live reply.' } })
  pushUpdate({ sessionUpdate: 'agent_thought_chunk', content: { type: 'text', text: 'Continuing active work' } })

  await until('bench live updates visible', async () => {
    const res = await node.peer.call('session.items', {
      session_id: sid,
      user_inputs: true,
      compact_events: true,
      highlights: true,
      meta_only: false,
    })
    return res.items.some((it) => it.kind === 'tool_use' && it.tool_name === 'mcp__persona__notify_user' && it.seq > stepIdx) &&
      res.items.some((it) => it.role === 'assistant' && it.text === 'Large active live reply.')
  })

  const meter = installIoMeter(t, agyDir)
  const req = {
    session_id: sid,
    user_inputs: true,
    compact_events: true,
    highlights: true,
    meta_only: true,
  }

  // Measure incremental live fast path across 5 runs (0 disk reads, 0 full remap).
  const fastTimes = []
  let fastRes
  for (let i = 0; i < 5; i++) {
    clearItemsStateCache()
    meter.reset()
    const t0 = performance.now()
    fastRes = await node.peer.call('session.items', req)
    fastTimes.push(performance.now() - t0)
    assert.equal(meter.stats.opens, 0, 'large active highlights fast path must open 0 disk files')
    assert.equal(meter.stats.readFiles, 0, 'large active highlights fast path must read 0 disk files')
    assert.equal(meter.stats.bytesRead, 0, 'large active highlights fast path must read 0 disk bytes')
    assert.equal(runtime._debugStats().itemsStateCacheCount, 0, 'incremental live fast path must not invoke full loadItemsSnapshot mapping')
  }

  // Measure cold full fallback path (strict_read: true -> full loadItemsSnapshot remapping all 30+ MiB of base steps).
  clearItemsStateCache()
  const tFull0 = performance.now()
  const fullRes = await node.peer.call('session.items', { ...req, strict_read: true })
  const fullColdMs = performance.now() - tFull0

  assert.deepEqual(fastRes, fullRes, 'large active fast path must exactly match full loadItemsSnapshot output')

  const median = (arr) => [...arr].sort((a, b) => a - b)[Math.floor(arr.length / 2)]
  const fastMedianMs = median(fastTimes)
  const speedup = fullColdMs / Math.max(fastMedianMs, 0.01)
  t.diagnostic(`Large active transcript (${(fileBytes / (1024 * 1024)).toFixed(1)} MiB, ${stepIdx} base steps): fast median=${fastMedianMs.toFixed(2)}ms, cold full fallback=${fullColdMs.toFixed(2)}ms, speedup=${speedup.toFixed(1)}x`)

  // Fast path should be much faster than full remap and stay low-latency even on loaded CI runners.
  assert.ok(fastMedianMs < 150, `expected fast median < 150ms, got ${fastMedianMs.toFixed(2)}ms`)
  assert.ok(fullColdMs > fastMedianMs * 5, `expected >=5x speedup (fast=${fastMedianMs.toFixed(2)}ms, full=${fullColdMs.toFixed(2)}ms)`)

  pushUpdate({ end: true })
  await until('bench turn ended', () => runtime.idle())
})
