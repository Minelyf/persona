import assert from 'node:assert/strict'
import fs, { appendFileSync, chmodSync, closeSync, mkdirSync, mkdtempSync, openSync, rmSync, statSync, utimesSync, writeFileSync, writeSync } from 'node:fs'
import { syncBuiltinESMExports } from 'node:module'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { monitorEventLoopDelay } from 'node:perf_hooks'
import { test } from 'node:test'
import { startFakeNode, until } from '../../runtime-sdk/testing/fake-node.js'
import { hasCachedTranscript, releaseColdTranscriptCaches } from '../lib/map.js'
import { createAgyRuntime } from '../lib/runtime.js'

const LARGE_ID = '11111111-1111-4111-8111-111111111111'
const SMALL_ID = '22222222-2222-4222-8222-222222222222'

function makeStep(index, text, extra = {}) {
  return {
    step_index: index,
    type: index % 20 === 0 ? 'USER_INPUT' : 'PLANNER_RESPONSE',
    source: index % 20 === 0 ? 'USER_EXPLICIT' : 'MODEL',
    status: 'DONE',
    created_at: `2026-12-31T08:${String(Math.floor(index / 60) % 60).padStart(2, '0')}:${String(index % 60).padStart(2, '0')}Z`,
    content: index % 20 === 0 ? `<USER_REQUEST>\n${text}\n</USER_REQUEST>` : text,
    ...extra,
  }
}

function writeSizedTranscript(brainDir, count, padLen) {
  const logs = join(brainDir, '.system_generated', 'logs')
  mkdirSync(logs, { recursive: true })
  const file = join(logs, 'transcript_full.jsonl')
  const pad = 'x'.repeat(padLen)
  const fd = openSync(file, 'w')
  try {
    let chunk = ''
    for (let i = 0; i < count; i++) {
      chunk += `${JSON.stringify(makeStep(i, `step-${i}-${pad}`))}\n`
      if (chunk.length >= 1 << 20) {
        writeSync(fd, chunk)
        chunk = ''
      }
    }
    if (chunk) writeSync(fd, chunk)
  } finally {
    closeSync(fd)
  }
  const past = new Date(Date.now() - 60_000)
  utimesSync(file, past, past)
  return { file, size: statSync(file).size }
}

function writeFakeAgy(root, { emitThoughts = false } = {}) {
  const bin = join(root, 'fake-agy')
  writeFileSync(bin, `#!${process.execPath}
import readline from 'node:readline'
const args = process.argv.slice(2)
if (args.includes('models')) {
  process.stdout.write(JSON.stringify([{ id: 'test-model', name: 'Test Model' }]) + '\\n')
  process.exit(0)
}
const rl = readline.createInterface({ input: process.stdin })
const send = (obj) => process.stdout.write(JSON.stringify(obj) + '\\n')
let timer, promptId
rl.on('line', (l) => {
  if (!l.trim()) return
  const msg = JSON.parse(l)
  if (msg.method === 'initialize') {
    send({ jsonrpc: '2.0', id: msg.id, result: { protocolVersion: 1, agentCapabilities: { loadSession: true } } })
  } else if (msg.method === 'session/load' || msg.method === 'session/resume') {
    send({ jsonrpc: '2.0', id: msg.id, result: { sessionId: msg.params?.sessionId || '${LARGE_ID}' } })
  } else if (msg.method === 'session/prompt') {
    promptId = msg.id
    if (${emitThoughts ? 'true' : 'false'}) {
      let n = 0
      timer = setInterval(() => {
        n++
        send({
          jsonrpc: '2.0',
          method: 'session/update',
          params: {
            sessionId: msg.params.sessionId,
            update: { sessionUpdate: 'agent_thought_chunk', content: { type: 'text', text: 'thinking-' + n + ' ' } },
          },
        })
      }, 60)
      timer.unref?.()
    }
  } else if (msg.method === 'session/cancel') {
    clearInterval(timer)
    send({ jsonrpc: '2.0', id: msg.id, result: {} })
    if (promptId !== undefined) {
      send({ jsonrpc: '2.0', id: promptId, result: { stopReason: 'cancelled' } })
      promptId = undefined
    }
  } else if (msg.id !== undefined) {
    send({ jsonrpc: '2.0', id: msg.id, result: {} })
  }
})
`)
  chmodSync(bin, 0o755)
  return bin
}

test('active cached large transcript polls incrementally without full sync reads and keeps small-session reads fast', { timeout: 25_000 }, async (t) => {
  const root = mkdtempSync(join(tmpdir(), 'agy-active-cached-poll-'))
  t.after(() => rmSync(root, { recursive: true, force: true }))
  const agyDir = join(root, '.gemini', 'antigravity')
  const cwd = join(root, 'work')
  mkdirSync(cwd, { recursive: true })
  const largeDir = join(agyDir, 'brain', LARGE_ID)
  const smallDir = join(agyDir, 'brain', SMALL_ID)
  const largeCount = 4100
  const large = writeSizedTranscript(largeDir, largeCount, 4050) // ~17.2 MiB (>16 MiB HUGE_TRANSCRIPT_READ_BYTES)
  const small = writeSizedTranscript(smallDir, 100, 4500) // ~0.46 MiB
  assert.ok(large.size > 16 * 1024 * 1024, `expected >16 MiB large transcript, got ${large.size}`)
  assert.ok(small.size > 300 * 1024 && small.size < 1024 * 1024)
  t.after(() => {
    releaseColdTranscriptCaches(largeDir, 0)
    releaseColdTranscriptCaches(smallDir, 0)
  })

  const fakeAgy = writeFakeAgy(root, { emitThoughts: true })
  const node = await startFakeNode(t, { features: ['prefer_running', 'assistant_pids', 'session_live'] })

  const origOpenSync = fs.openSync
  const origReadSync = fs.readSync
  const origReadFileSync = fs.readFileSync
  const fds = new Map()
  const stats = { largeSyncReadFiles: 0, largeSyncReadBytes: 0 }
  fs.openSync = function wrappedOpenSync(p, ...rest) {
    const fd = origOpenSync.call(this, p, ...rest)
    if (String(p) === large.file) fds.set(fd, true)
    return fd
  }
  fs.readSync = function wrappedReadSync(fd, ...rest) {
    const n = origReadSync.call(this, fd, ...rest)
    if (fds.has(fd) && n > 0) stats.largeSyncReadBytes += n
    return n
  }
  fs.readFileSync = function wrappedReadFileSync(p, ...rest) {
    if (String(p) === large.file) stats.largeSyncReadFiles++
    return origReadFileSync.call(this, p, ...rest)
  }
  syncBuiltinESMExports()
  t.after(() => {
    fs.openSync = origOpenSync
    fs.readSync = origReadSync
    fs.readFileSync = origReadFileSync
    syncBuiltinESMExports()
  })

  const rt = createAgyRuntime({
    agyDir,
    home: root,
    agyBin: fakeAgy,
    socketPath: node.path,
    exportPollMs: 40,
    watchPollMs: 40,
    refreshMs: 0,
    pushMinIntervalMs: 500,
    liveListPushMs: 600,
    env: { PATH: process.env.PATH || '/usr/bin:/bin' },
  })
  t.after(() => rt.stop())
  await rt.start()
  await node.ready
  await until('sessions listed', () => (node.last('runtime.sessions')?.sessions?.length ?? 0) >= 2, 10_000)

  // Start an active turn on the large transcript (pins it in transcriptCache via protectActiveTranscript).
  await node.peer.call('session.watch', { session_id: `agy-${LARGE_ID}` })
  await node.peer.call('session.send', { session_id: `agy-${LARGE_ID}`, text: 'start active turn' })
  await new Promise((r) => setTimeout(r, 150))
  assert.equal(hasCachedTranscript(large.file), true, 'active turn must keep large transcript cached')

  stats.largeSyncReadFiles = 0
  stats.largeSyncReadBytes = 0
  const evBase = node.events.length
  const lag = monitorEventLoopDelay({ resolution: 1 })
  lag.enable()
  const smallLatencies = []

  // Append 12 new steps while exportPollMs (40ms) and live thoughts are firing, interleaved with small-session reads.
  for (let i = 0; i < 12; i++) {
    appendFileSync(large.file, `${JSON.stringify(makeStep(largeCount + i, `live-append-${i}`))}\n`)
    await new Promise((r) => setTimeout(r, 50))
    const t0 = performance.now()
    const res = await node.peer.call('session.items', { session_id: `agy-${SMALL_ID}`, turns: 2 })
    smallLatencies.push(performance.now() - t0)
    assert.ok(Array.isArray(res.items) && res.items.length > 0, 'small session must return items')
  }
  lag.disable()

  const addedEvents = node.events.slice(evBase)
  const sessionPushes = addedEvents.filter((e) => e.event === 'runtime.sessions').length
  const maxSmallMs = Math.max(...smallLatencies)
  const p99LagMs = lag.percentile(99) / 1e6

  assert.equal(stats.largeSyncReadFiles, 0, 'active cached large transcript must never fall back to sync readFileSync')
  assert.ok(
    stats.largeSyncReadBytes < 2 * 1024 * 1024,
    `incremental delta reads should read <2 MiB across 12 appends on ${large.size}B file, read ${stats.largeSyncReadBytes}B`,
  )
  assert.ok(maxSmallMs < 500, `small-session read must stay fast during active large polling, worst=${maxSmallMs.toFixed(1)}ms`)
  assert.ok(p99LagMs < 100, `event-loop P99 delay must stay low, got ${p99LagMs.toFixed(1)}ms`)
  assert.ok(sessionPushes <= 3, `live routine sessionsChanged pushes must be throttled, got ${sessionPushes}`)

  await node.peer.call('session.interrupt', { session_id: `agy-${LARGE_ID}` }).catch(() => {})
})

test('exportPlannerHasMoreCalls reconciles parallel tools without delta fallback and skips huge sync reads', { timeout: 25_000 }, async (t) => {
  const root = mkdtempSync(join(tmpdir(), 'agy-export-planner-fallback-'))
  t.after(() => rmSync(root, { recursive: true, force: true }))
  const agyDir = join(root, '.gemini', 'antigravity')
  const cwd = join(root, 'work')
  mkdirSync(cwd, { recursive: true })

  const normId = '33333333-3333-4333-8333-333333333333'
  const hugeId = '44444444-4444-4444-8444-444444444444'
  const normDir = join(agyDir, 'brain', normId)
  const hugeDir = join(agyDir, 'brain', hugeId)
  const normLogs = join(normDir, '.system_generated', 'logs')
  mkdirSync(normLogs, { recursive: true })
  const normFile = join(normLogs, 'transcript_full.jsonl')

  const seedSteps = [
    { step_index: 0, type: 'USER_INPUT', source: 'USER_EXPLICIT', status: 'DONE', created_at: '2026-12-31T08:00:00Z', content: '<USER_REQUEST>\ninitial seed request with extra padding text\n</USER_REQUEST>' },
    { step_index: 1, type: 'PLANNER_RESPONSE', source: 'MODEL', status: 'DONE', created_at: '2026-12-31T08:00:01Z', content: 'initial seed reply with extra padding text' },
  ]
  const writeJsonl = (file, steps) => writeFileSync(file, `${steps.map((s) => JSON.stringify(s)).join('\n')}\n`)
  writeJsonl(normFile, seedSteps)

  const hugeCount = 4100
  const huge = writeSizedTranscript(hugeDir, hugeCount, 4050)
  assert.ok(huge.size > 16 * 1024 * 1024)
  t.after(() => {
    releaseColdTranscriptCaches(normDir, 0)
    releaseColdTranscriptCaches(hugeDir, 0)
  })

  // Scripted fake agy controlled via a command file so the test can drive exact tool_call / tool_call_update ordering.
  const cmdFile = join(root, 'acp-cmds.jsonl')
  const rpcFile = join(root, 'acp-rpcs.jsonl')
  writeFileSync(cmdFile, '')
  writeFileSync(rpcFile, '')
  const fakeAgy = join(root, 'fake-agy-scripted')
  writeFileSync(fakeAgy, `#!${process.execPath}
import fs from 'node:fs'
import readline from 'node:readline'
const args = process.argv.slice(2)
if (args.includes('models')) {
  process.stdout.write(JSON.stringify([{ id: 'test-model', name: 'Test Model' }]) + '\\n')
  process.exit(0)
}
const send = (obj) => process.stdout.write(JSON.stringify(obj) + '\\n')
const prompts = new Map()
let offset = 0
const poll = setInterval(() => {
  try {
    const text = fs.readFileSync(${JSON.stringify(cmdFile)}, 'utf8')
    if (text.length <= offset) return
    const chunk = text.slice(offset)
    offset = text.length
    for (const line of chunk.split('\\n').filter(Boolean)) {
      const ev = JSON.parse(line)
      if (ev.end) {
        const id = prompts.get(ev.sessionId)
        if (id !== undefined) {
          prompts.delete(ev.sessionId)
          send({ jsonrpc: '2.0', id, result: { stopReason: 'end_turn' } })
        }
      } else {
        send({ jsonrpc: '2.0', method: 'session/update', params: { sessionId: ev.sessionId, update: ev.update } })
      }
    }
  } catch {}
}, 15)
poll.unref?.()
const rl = readline.createInterface({ input: process.stdin })
rl.on('line', (l) => {
  if (!l.trim()) return
  const msg = JSON.parse(l)
  if (msg.method) fs.appendFileSync(${JSON.stringify(rpcFile)}, JSON.stringify({ method: msg.method, sessionId: msg.params?.sessionId }) + '\\n')
  if (msg.method === 'initialize') {
    send({ jsonrpc: '2.0', id: msg.id, result: { protocolVersion: 1, agentCapabilities: { loadSession: true } } })
  } else if (msg.method === 'session/load' || msg.method === 'session/resume') {
    send({ jsonrpc: '2.0', id: msg.id, result: { sessionId: msg.params?.sessionId } })
  } else if (msg.method === 'session/prompt') {
    prompts.set(msg.params.sessionId, msg.id)
  } else if (msg.method === 'session/cancel') {
    const id = prompts.get(msg.params?.sessionId)
    prompts.delete(msg.params?.sessionId)
    send({ jsonrpc: '2.0', id: msg.id, result: {} })
    if (id !== undefined) send({ jsonrpc: '2.0', id, result: { stopReason: 'cancelled' } })
  } else if (msg.id !== undefined) {
    send({ jsonrpc: '2.0', id: msg.id, result: {} })
  }
})
`)
  chmodSync(fakeAgy, 0o755)
  const emit = (ev) => appendFileSync(cmdFile, `${JSON.stringify(ev)}\n`)
  const hasPrompt = (sid) => fs.readFileSync(rpcFile, 'utf8').split('\n').filter(Boolean).some((line) => {
    const r = JSON.parse(line)
    return r.method === 'session/prompt' && r.sessionId === sid
  })

  const node = await startFakeNode(t, { features: ['prefer_running', 'assistant_pids', 'session_live'] })
  const rt = createAgyRuntime({
    agyDir,
    home: root,
    agyBin: fakeAgy,
    socketPath: node.path,
    exportPollMs: 40,
    watchPollMs: 40,
    refreshMs: 0,
    pushDelayMs: 10,
    env: { PATH: process.env.PATH || '/usr/bin:/bin' },
  })
  t.after(() => rt.stop())
  await rt.start()
  await node.ready
  await until('both sessions listed', () => (node.last('runtime.sessions')?.sessions?.length ?? 0) >= 2, 10_000)

  // Part 1: Normal transcript where file rewrite invalidates turn.exportCursor so pollTurnExportDeltaSync returns null.
  // exportPlannerHasMoreCalls must take the non-delta fallback without ReferenceError and keep parallel tools on one seq.
  await node.peer.call('session.send', { session_id: `agy-${normId}`, text: 'Run two tools in parallel' })
  await until('norm prompt started', () => hasPrompt(normId), 5_000)

  const stepArgs = { steps: [{ title: 'Step 1', status: 'in_progress' }] }
  const cmdArgs = { CommandLine: 'echo hi', WaitMsBeforeAsync: 5000 }
  // Rewrite step 0/1 shorter + include the exported PLANNER_RESPONSE with both parallel calls so prefix hash changes
  // and pollTurnExportDeltaSync falls back to null.
  writeJsonl(normFile, [
    { step_index: 0, type: 'USER_INPUT', source: 'USER_EXPLICIT', status: 'DONE', created_at: '2026-12-31T08:00:00Z', content: '<USER_REQUEST>\nrewritten\n</USER_REQUEST>' },
    { step_index: 1, type: 'PLANNER_RESPONSE', source: 'MODEL', status: 'DONE', created_at: '2026-12-31T08:00:01Z', content: 'ok' },
    { step_index: 2, type: 'USER_INPUT', source: 'USER_EXPLICIT', status: 'DONE', created_at: '2026-12-31T08:01:00Z', content: '<USER_REQUEST>\nRun two tools in parallel\n</USER_REQUEST>' },
    { step_index: 3, type: 'PLANNER_RESPONSE', source: 'MODEL', status: 'RUNNING', created_at: '2026-12-31T08:01:01Z', tool_calls: [{ name: 'update_steps', args: stepArgs }, { name: 'run_command', args: cmdArgs }] },
  ])

  emit({ sessionId: normId, update: { sessionUpdate: 'tool_call', toolCallId: 'p-1', _meta: { toolName: 'update_steps' }, rawInput: stepArgs } })
  emit({ sessionId: normId, update: { sessionUpdate: 'tool_call_update', toolCallId: 'p-1', status: 'completed', content: [], rawOutput: {} } })
  await until('first parallel tool completed live', async () => {
    const p = await node.peer.call('session.items', { session_id: `agy-${normId}` })
    return p.committed_to_seq !== undefined && p.items.some((i) => i.kind === 'tool_result') ? p : null
  }, 5_000)
  emit({ sessionId: normId, update: { sessionUpdate: 'tool_call', toolCallId: 'p-2', _meta: { toolName: 'run_command' }, rawInput: cmdArgs } })
  emit({ sessionId: normId, update: { sessionUpdate: 'tool_call_update', toolCallId: 'p-2', status: 'completed', rawOutput: 'hi\n' } })

  const normItems = await until('both parallel tools rendered on live turn', async () => {
    const p = await node.peer.call('session.items', { session_id: `agy-${normId}` })
    const toolUses = p.items.filter((i) => i.kind === 'tool_use')
    return p.committed_to_seq !== undefined && toolUses.length === 2 ? p : null
  }, 5_000)
  const uses = normItems.items.filter((i) => i.kind === 'tool_use')
  assert.equal(uses.length, 2, 'both parallel tool calls must be present')
  assert.equal(uses[0].seq, uses[1].seq, 'exportPlannerHasMoreCalls fallback must keep parallel tool_use items on one PLANNER_RESPONSE seq')
  await node.peer.call('session.interrupt', { session_id: `agy-${normId}` }).catch(() => {})

  // Part 2: Huge (>16 MiB) transcript where exportCursor falls back (file truncated/rewritten):
  // exportPlannerHasMoreCalls must hit isHugeTranscript(rawId) and return false without synchronous readFileSync.
  await node.peer.call('session.send', { session_id: `agy-${hugeId}`, text: 'Run tool on huge file' })
  await until('huge prompt started', () => hasPrompt(hugeId), 5_000)

  // Shrink file by 1 byte at tail so readTranscriptDeltaSync returns fallback (size < cursor.byteLength) while staying >16 MiB.
  fs.truncateSync(huge.file, huge.size - 1)
  assert.ok(statSync(huge.file).size > 16 * 1024 * 1024)

  let hugeSyncReadFiles = 0
  const origReadFileSync = fs.readFileSync
  fs.readFileSync = function wrappedReadFileSync(p, ...rest) {
    if (String(p) === huge.file) hugeSyncReadFiles++
    return origReadFileSync.call(this, p, ...rest)
  }
  syncBuiltinESMExports()
  t.after(() => {
    fs.readFileSync = origReadFileSync
    syncBuiltinESMExports()
  })

  emit({ sessionId: hugeId, update: { sessionUpdate: 'tool_call', toolCallId: 'h-1', _meta: { toolName: 'run_command' }, rawInput: cmdArgs } })
  emit({ sessionId: hugeId, update: { sessionUpdate: 'tool_call_update', toolCallId: 'h-1', status: 'completed', rawOutput: 'ok\n' } })
  await new Promise((r) => setTimeout(r, 120))

  assert.equal(hugeSyncReadFiles, 0, 'exportPlannerHasMoreCalls must not trigger sync readFileSync on >16 MiB transcript when delta falls back')
  await node.peer.call('session.interrupt', { session_id: `agy-${hugeId}` }).catch(() => {})
})
