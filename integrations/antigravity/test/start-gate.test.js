import assert from 'node:assert/strict'
import { test } from 'node:test'
import { performance } from 'node:perf_hooks'
import { boundedOption, waitForColdStart } from '../lib/start-gate.js'

test('configuration preserves defaults and bounds memory and wait overrides', () => {
  assert.equal(boundedOption(undefined, 25 * 60000, 86400000), 1500000)
  assert.equal(boundedOption(undefined, 4, 64), 4)
  assert.equal(boundedOption(undefined, 12000, 15000), 12000)
  for (const v of [-1, 'bad', Infinity, NaN]) assert.equal(boundedOption(v, 4, 64), 4)
  assert.equal(boundedOption('0', 4, 64), 0)
  assert.equal(boundedOption('999', 4, 64), 64)
  assert.equal(boundedOption('999999', 12000, 15000), 15000)
})

test('deadline clamps the last poll instead of adding another full polling interval', async () => {
  const logs = []
  const since = performance.now()
  await waitForColdStart({ busy: () => true, signal: new AbortController().signal, maxMs: 60, pollMs: 500, log: m => logs.push(m) })
  const elapsed = performance.now() - since
  assert.ok(elapsed >= 55 && elapsed < 400, `elapsed=${elapsed}`)
  assert.match(logs.at(-1), /timeout/)
})

test('an idle directory starts immediately and has no wait log', async () => {
  const logs = []
  await waitForColdStart({ busy: () => false, signal: new AbortController().signal, log: m => logs.push(m) })
  assert.deepEqual(logs, [])
})
