import { performance } from 'node:perf_hooks'
import { setTimeout as delay } from 'node:timers/promises'

export function boundedOption(value, fallback, max) {
  if (value === undefined || value === '') return fallback
  const n = Number(value)
  return Number.isFinite(n) && n >= 0 ? Math.min(Math.floor(n), max) : fallback
}

// This is a courtesy window, not an inter-process lock. Never extend the deadline
// when activity changes: a new user message must eventually start even if busy.
export async function waitForColdStart({ busy, signal, log = () => {}, maxMs = 12_000, pollMs = 250 }) {
  const deadline = performance.now() + maxMs
  let waiting = false
  while (!signal.aborted && performance.now() < deadline && busy()) {
    if (!waiting) {
      waiting = true
      log(JSON.stringify({ event: 'agy_cold_start_gate', outcome: 'waiting', maxMs }))
    }
    await delay(Math.min(pollMs, Math.max(0, deadline - performance.now())), undefined, { signal })
  }
  signal.throwIfAborted()
  if (waiting) log(JSON.stringify({ event: 'agy_cold_start_gate', outcome: performance.now() >= deadline ? 'timeout' : 'idle' }))
}
