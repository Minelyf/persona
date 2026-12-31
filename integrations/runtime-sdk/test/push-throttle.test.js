import assert from 'node:assert/strict'
import { test } from 'node:test'
import { createRuntime } from '../index.js'
import { startFakeNode, until } from '../testing/fake-node.js'

test('pushMinIntervalMs coalesces routine sessionsChanged bursts while urgent pushes flush immediately', { timeout: 10_000 }, async (t) => {
  const node = await startFakeNode(t, { features: ['prefer_running', 'assistant_pids'] })
  let listCalls = 0
  let tick = 0
  const baseRows = Array.from({ length: 20 }, (_, i) => ({
    session_id: `s-${i}`,
    status: i < 4 ? 'working' : 'done',
    rev: 10,
  }))
  const rt = createRuntime({
    async listSessions() {
      listCalls++
      const tVal = tick
      return baseRows.map((r, i) => (i < 4 ? { ...r, rev: 10 + tVal } : r))
    },
    async items() { return { items: [], to_seq: 0 } },
    async start() { return { session: baseRows[0] } },
    async send() { return {} },
  }, {
    runtime: 'throttle-test',
    assistant: true,
    socketPath: node.path,
    refreshMs: 0,
    pushDelayMs: 40,
    pushMinIntervalMs: 350,
  })
  t.after(() => rt.stop())
  await rt.start()
  await node.ready
  await until('initial sessions', () => node.all('runtime.sessions').length >= 1, 5000)

  const evBase = node.events.length
  listCalls = 0

  // Emit 12 routine sessionsChanged() bursts over ~300ms (< pushMinIntervalMs).
  for (let i = 1; i <= 12; i++) {
    tick = i
    rt.sessionsChanged()
    await new Promise((r) => setTimeout(r, 20))
  }
  await new Promise((r) => setTimeout(r, 420))

  const afterBurst = node.events.slice(evBase).filter((e) => e.event === 'runtime.sessions')
  assert.ok(listCalls <= 2, `expected <=2 coalesced listSessions calls during burst, got ${listCalls}`)
  assert.ok(afterBurst.length <= 2, `expected <=2 runtime.sessions frames during burst, got ${afterBurst.length}`)
  const latestRev = afterBurst.at(-1)?.params?.sessions?.[0]?.rev
  assert.equal(latestRev, 10 + 12, 'coalesced push must publish the latest state')

  // Urgent push (delay 0) and waitingOnUser() must bypass pushMinIntervalMs immediately.
  tick = 99
  const tUrgent = performance.now()
  rt.sessionsChanged(0)
  await until('urgent rev 109', () => node.last('runtime.sessions')?.sessions?.[0]?.rev === 109, 250)
  assert.ok(performance.now() - tUrgent < 200, 'sessionsChanged(0) must bypass pushMinIntervalMs')

  const release = rt.waitingOnUser('s-0')
  const tWait = performance.now()
  await until('blocked status', () => node.last('runtime.sessions')?.sessions?.[0]?.status === 'blocked', 250)
  assert.ok(performance.now() - tWait < 200, 'waitingOnUser must bypass pushMinIntervalMs')
  release()
})

test('reportAssistantPids deduplicates unchanged snapshots across pushes and replays after hub reconnect', { timeout: 10_000 }, async (t) => {
  const node = await startFakeNode(t, { features: ['assistant_pids'] })
  let tick = 0
  const rt = createRuntime({
    async listSessions() { return [{ session_id: 's-1', status: 'working', rev: ++tick }] },
    async items() { return { items: [], to_seq: 0 } },
    async start() { return { session: { session_id: 's-1', status: 'working' } } },
    async send() { return {} },
  }, {
    runtime: 'pid-dedup-test',
    assistant: true,
    socketPath: node.path,
    refreshMs: 0,
    pushDelayMs: 20,
  })
  t.after(() => rt.stop())
  await rt.start()
  await node.ready
  await until('initial sessions', () => node.all('runtime.sessions').length >= 1, 5000)

  rt.assistantPid('s-1', 4242)
  await until('first pid snapshot', () => node.all('runtime.assistant_pids').some((p) => p?.pids?.['s-1'] === 4242), 2000)
  const pidCountAfterSet = node.all('runtime.assistant_pids').length

  // Multiple session list pushes with unchanged assistant PIDs must not resend runtime.assistant_pids.
  for (let i = 0; i < 4; i++) {
    await rt.pushNow()
  }
  await new Promise((r) => setTimeout(r, 60))
  assert.equal(
    node.all('runtime.assistant_pids').length,
    pidCountAfterSet,
    'unchanged assistant PIDs must not be re-emitted on every runtime.sessions push',
  )

  // Updating a PID emits once.
  rt.assistantPid('s-1', 4343)
  await until('updated pid snapshot', () => node.last('runtime.assistant_pids')?.pids?.['s-1'] === 4343, 2000)
  const pidCountAfterUpdate = node.all('runtime.assistant_pids').length
  assert.equal(pidCountAfterUpdate, pidCountAfterSet + 1)

  // Explicit assistantPid() repeat still notifies the node (e.g. before first resume with a delayed session list).
  rt.assistantPid('s-1', 4343)
  await until('explicit repeat pid snapshot', () => node.all('runtime.assistant_pids').length >= pidCountAfterUpdate + 1, 2000)
  const pidCountAfterRepeat = node.all('runtime.assistant_pids').length
  assert.equal(pidCountAfterRepeat, pidCountAfterUpdate + 1)

  // Hub disconnect + reconnect resets dedup and replays the current snapshot once.
  node.peer.notify('runtime.hub', { connected: false })
  await new Promise((r) => setTimeout(r, 30))
  node.peer.notify('runtime.hub', { connected: true })
  await until('replayed pid snapshot after hub return', () => node.all('runtime.assistant_pids').length >= pidCountAfterRepeat + 1, 2000)
  assert.deepEqual(node.last('runtime.assistant_pids')?.pids, { 's-1': 4343 })
})
