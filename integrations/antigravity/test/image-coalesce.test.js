import assert from 'node:assert/strict'
import fs, { appendFileSync, mkdirSync, mkdtempSync, rmSync, statSync, writeFileSync } from 'node:fs'
import fsPromises from 'node:fs/promises'
import { syncBuiltinESMExports } from 'node:module'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import { startFakeNode } from '../../runtime-sdk/testing/fake-node.js'
import {
  clearCheckpointIndexes,
  indexMediaSteps,
  indexMediaStepsAsync,
  stepsToItemsAsync,
} from '../lib/map.js'
import { createAgyRuntime } from '../lib/runtime.js'

// 1x1 PNGs with distinct pixel colors so every image payload is uniquely verifiable.
const PNGS = [
  Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==', 'base64'),
  Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==', 'base64'),
  Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==', 'base64'),
  Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8/5+hHgAHggJ/PchI7wAAAABJRU5ErkJggg==', 'base64'),
  Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP4//8/AwAI/AL+X2VINAAAAABJRU5ErkJggg==', 'base64'),
  Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNgYGBgAAAABAABJzQnCgAAAABJRU5ErkJggg==', 'base64'),
]

function line(step) {
  return JSON.stringify(step) + '\n'
}

function installReadMeter(t, targetFile) {
  const origOpenSync = fs.openSync
  const origReadSync = fs.readSync
  const origCloseSync = fs.closeSync
  const origReadFileSync = fs.readFileSync
  const origOpenAsync = fsPromises.open
  const origReadFileAsync = fsPromises.readFile
  const trackedFds = new Set()
  let insideReadFile = 0
  const stats = { opens: 0, reads: 0, bytesRead: 0 }
  const matches = (p) => p === targetFile

  fs.openSync = function (path, ...rest) {
    const fd = origOpenSync.call(this, path, ...rest)
    if (matches(path) && insideReadFile === 0) {
      trackedFds.add(fd)
      stats.opens++
    }
    return fd
  }
  fs.readSync = function (fd, ...rest) {
    const n = origReadSync.call(this, fd, ...rest)
    if (trackedFds.has(fd) && n > 0) {
      stats.reads++
      stats.bytesRead += n
    }
    return n
  }
  fs.closeSync = function (fd) {
    trackedFds.delete(fd)
    return origCloseSync.call(this, fd)
  }
  fs.readFileSync = function (path, ...rest) {
    const hit = matches(path)
    if (hit) insideReadFile++
    try {
      const data = origReadFileSync.call(this, path, ...rest)
      if (hit) {
        stats.opens++
        stats.reads++
        stats.bytesRead += Buffer.isBuffer(data) ? data.length : Buffer.byteLength(String(data))
      }
      return data
    } finally {
      if (hit) insideReadFile--
    }
  }
  fsPromises.open = async function (path, ...rest) {
    const fh = await origOpenAsync.call(this, path, ...rest)
    if (matches(path)) {
      stats.opens++
      const origRead = fh.read.bind(fh)
      fh.read = async function (...args) {
        const res = await origRead(...args)
        if (res?.bytesRead > 0) {
          stats.reads++
          stats.bytesRead += res.bytesRead
        }
        return res
      }
    }
    return fh
  }
  fsPromises.readFile = async function (path, ...rest) {
    const data = await origReadFileAsync.call(this, path, ...rest)
    if (matches(path)) {
      stats.opens++
      stats.reads++
      stats.bytesRead += Buffer.isBuffer(data) ? data.length : Buffer.byteLength(String(data))
    }
    return data
  }
  syncBuiltinESMExports()
  t.after(() => {
    fs.openSync = origOpenSync
    fs.readSync = origReadSync
    fs.closeSync = origCloseSync
    fs.readFileSync = origReadFileSync
    fsPromises.open = origOpenAsync
    fsPromises.readFile = origReadFileAsync
    syncBuiltinESMExports()
  })
  return stats
}

function makeLargeSession(t, { totalSteps = 1200, payloadPadBytes = 2000, imageSteps = [] } = {}) {
  const root = mkdtempSync(join(tmpdir(), 'agy-img-coalesce-'))
  t.after(() => rmSync(root, { recursive: true, force: true }))
  const agyDir = join(root, '.gemini', 'antigravity-cli')
  const rawId = '11111111-2222-4333-8444-555555555555'
  const brain = join(agyDir, 'brain', rawId)
  const logs = join(brain, '.system_generated', 'logs')
  mkdirSync(logs, { recursive: true })
  const file = join(logs, 'transcript_full.jsonl')

  const pad = 'x'.repeat(payloadPadBytes)
  const imageByStep = new Map(imageSteps.map((s) => [s.stepIndex, s]))
  const lines = []
  for (let i = 0; i < totalSteps; i++) {
    const ts = `2026-12-31T00:${String(Math.floor(i / 60) % 60).padStart(2, '0')}:${String(i % 60).padStart(2, '0')}.${String(i % 1000).padStart(3, '0')}Z`
    const imgSpec = imageByStep.get(i)
    if (imgSpec) {
      const imgFile = join(brain, imgSpec.fileName)
      writeFileSync(imgFile, imgSpec.png)
      if (imgSpec.type === 'GENERIC') {
        lines.push(line({
          step_index: i,
          type: 'GENERIC',
          status: 'DONE',
          created_at: ts,
          content: `tool output ${i}`,
          media: [{ uri: `file://${imgFile}`, mime_type: 'image/png' }],
        }))
      } else {
        lines.push(line({
          step_index: i,
          type: 'USER_INPUT',
          source: 'USER_EXPLICIT',
          status: 'DONE',
          created_at: ts,
          content: `<USER_REQUEST>\nimage prompt ${i}\n</USER_REQUEST>`,
          media: [{ uri: `file://${imgFile}`, mime_type: 'image/png' }],
        }))
      }
      continue
    }
    lines.push(line({
      step_index: i,
      source: i % 2 === 0 ? 'USER_EXPLICIT' : 'MODEL',
      type: i % 2 === 0 ? 'USER_INPUT' : 'PLANNER_RESPONSE',
      status: 'DONE',
      created_at: ts,
      content: `step-${i} ${pad}`,
    }))
  }
  writeFileSync(file, lines.join(''))
  return { root, agyDir, rawId, sessionId: `agy-${rawId}`, brain, file }
}

test('5 concurrent session.image calls on an active >2 MiB transcript share a single scan and cache subsequent hits', async (t) => {
  const imageSpecs = [
    { stepIndex: 100, fileName: 'img0.png', png: PNGS[0], type: 'USER_INPUT' },
    { stepIndex: 350, fileName: 'img1.png', png: PNGS[1], type: 'GENERIC' },
    { stepIndex: 620, fileName: 'img2.png', png: PNGS[2], type: 'USER_INPUT' },
    { stepIndex: 900, fileName: 'img3.png', png: PNGS[3], type: 'GENERIC' },
    { stepIndex: 1180, fileName: 'img4.png', png: PNGS[4], type: 'USER_INPUT' },
  ]
  const fx = makeLargeSession(t, { totalSteps: 1200, payloadPadBytes: 2200, imageSteps: imageSpecs })
  const fileSize = statSync(fx.file).size
  assert.ok(fileSize > 2 * 1024 * 1024, `expected >2 MiB transcript, got ${fileSize}`)

  // Discover exact item IDs using indexMediaSteps parity.
  const rawSteps = fs.readFileSync(fx.file, 'utf8').trim().split('\n').map((l) => JSON.parse(l))
  const indexed = indexMediaSteps(rawSteps)
  const itemIds = [...indexed.keys()]
  assert.equal(itemIds.length, 5)

  clearCheckpointIndexes(fx.file)
  const node = await startFakeNode(t)
  const runtime = createAgyRuntime({
    agyBin: join(fx.root, 'missing-agy'),
    socketPath: node.path,
    home: fx.root,
    agyDir: fx.agyDir,
    watchPollMs: 60_000,
    log: () => {},
  })
  t.after(async () => {
    await runtime.stop()
  })
  runtime.start()
  await node.ready

  const meter = installReadMeter(t, fx.file)

  // Fire 5 concurrent session.image requests for 5 distinct images.
  const firstBatch = await Promise.all(
    itemIds.map((item_id) => node.peer.call('session.image', { session_id: fx.sessionId, item_id })),
  )
  for (let i = 0; i < 5; i++) {
    assert.equal(firstBatch[i].mime, 'image/png')
    assert.equal(firstBatch[i].data, PNGS[i].toString('base64'))
  }
  // All 5 concurrent calls must coalesce into at most a single transcript read (not 5x fileSize).
  assert.equal(meter.opens, 1, `expected 1 transcript open for 5 concurrent image calls, got ${meter.opens}`)
  assert.ok(
    meter.bytesRead <= fileSize * 1.1,
    `expected <= 1x fileSize bytes read (${fileSize}), got ${meter.bytesRead}`,
  )

  // Second wave for the same version hits the in-memory media index cache with zero transcript reads.
  meter.opens = 0
  meter.reads = 0
  meter.bytesRead = 0
  const secondBatch = await Promise.all(
    itemIds.map((item_id) => node.peer.call('session.image', { session_id: fx.sessionId, item_id })),
  )
  for (let i = 0; i < 5; i++) {
    assert.equal(secondBatch[i].data, PNGS[i].toString('base64'))
  }
  assert.equal(meter.opens, 0, `expected 0 transcript opens on cached media index hit, got ${meter.opens}`)
  assert.equal(meter.bytesRead, 0, `expected 0 transcript bytes on cached media index hit, got ${meter.bytesRead}`)

  // Appending a new image invalidates the cached version and resolves the new image cleanly.
  const img5Path = join(fx.brain, 'img5.png')
  writeFileSync(img5Path, PNGS[5])
  const step5 = {
    step_index: 1200,
    type: 'GENERIC',
    status: 'DONE',
    created_at: '2026-12-31T01:00:00.000Z',
    content: 'new image',
    media: [{ uri: `file://${img5Path}`, mime_type: 'image/png' }],
  }
  appendFileSync(fx.file, line(step5))
  const [newItemId] = [...indexMediaSteps([step5], { stepOffset: 1200 }).keys()]
  const appendedRes = await node.peer.call('session.image', { session_id: fx.sessionId, item_id: newItemId })
  assert.equal(appendedRes.mime, 'image/png')
  assert.equal(appendedRes.data, PNGS[5].toString('base64'))
})

test('active growing >2 MiB transcript with checkpoint reads only the appended tail slice for tail images', async (t) => {
  const fx = makeLargeSession(t, {
    totalSteps: 1200,
    payloadPadBytes: 2200,
    imageSteps: [{ stepIndex: 100, fileName: 'early.png', png: PNGS[0], type: 'USER_INPUT' }],
  })
  const baseSize = statSync(fx.file).size
  assert.ok(baseSize > 2 * 1024 * 1024)

  const node = await startFakeNode(t)
  const runtime = createAgyRuntime({
    agyBin: join(fx.root, 'missing-agy'),
    socketPath: node.path,
    home: fx.root,
    agyDir: fx.agyDir,
    watchPollMs: 60_000,
    log: () => {},
  })
  t.after(async () => {
    await runtime.stop()
  })
  runtime.start()
  await node.ready

  // Seed checkpoint index via one session.items call.
  const initialPage = await node.peer.call('session.items', { session_id: fx.sessionId, limit: 20 })
  assert.ok(initialPage.items.length > 0)

  // Append 5 new tail images (only a few KB beyond the checkpoint boundary).
  const tailSteps = []
  for (let k = 0; k < 5; k++) {
    const imgPath = join(fx.brain, `tail-${k}.png`)
    writeFileSync(imgPath, PNGS[k])
    tailSteps.push({
      step_index: 1200 + k,
      type: k % 2 === 0 ? 'USER_INPUT' : 'GENERIC',
      source: 'USER_EXPLICIT',
      status: 'DONE',
      created_at: `2026-12-31T02:00:0${k}.000Z`,
      content: `tail image ${k}`,
      media: [{ uri: `file://${imgPath}`, mime_type: 'image/png' }],
    })
  }
  appendFileSync(fx.file, tailSteps.map(line).join(''))
  const tailItemIds = [...indexMediaSteps(tailSteps, { stepOffset: 1200 }).keys()]
  assert.equal(tailItemIds.length, 5)

  const meter = installReadMeter(t, fx.file)
  const tailResults = await Promise.all(
    tailItemIds.map((item_id) => node.peer.call('session.image', { session_id: fx.sessionId, item_id })),
  )
  for (let k = 0; k < 5; k++) {
    assert.equal(tailResults[k].mime, 'image/png')
    assert.equal(tailResults[k].data, PNGS[k].toString('base64'))
  }
  assert.equal(meter.opens, 1, `expected 1 coalesced tail slice open, got ${meter.opens}`)
  assert.ok(
    meter.bytesRead < 64 * 1024,
    `expected tail-only slice read (<64 KiB) instead of full ${baseSize} B transcript, got ${meter.bytesRead} B`,
  )
})

test('indexMediaSteps and indexMediaStepsAsync match stepsToItemsAsync across edge cases', async (t) => {
  const root = mkdtempSync(join(tmpdir(), 'agy-media-parity-'))
  t.after(() => rmSync(root, { recursive: true, force: true }))
  const imgA = join(root, 'a.png')
  const imgB = join(root, 'b.png')
  const imgC = join(root, 'c.png')
  writeFileSync(imgA, PNGS[0])
  writeFileSync(imgB, PNGS[1])
  writeFileSync(imgC, PNGS[2])

  const steps = [
    {
      step_index: 0,
      type: 'USER_INPUT',
      source: 'USER_EXPLICIT',
      status: 'DONE',
      created_at: '2026-12-31T00:00:00Z',
      content: `<USER_REQUEST>\nSee attached\n<attached_images>\n${imgA}\n</attached_images>\n</USER_REQUEST>`,
      media: [
        { uri: `file://${imgA}`, mime_type: 'image/png' }, // deduped by attached_images
        { uri: `file://${imgB}`, mime_type: 'image/png' }, // kept
        { uri: `file://${imgB}`, mime_type: 'application/pdf' }, // non-image ignored
      ],
    },
    {
      step_index: 1,
      type: 'USER_INPUT',
      source: 'USER_IMPLICIT', // non-explicit ignored
      status: 'DONE',
      created_at: '2026-12-31T00:00:01Z',
      content: 'implicit',
      media: [{ uri: `file://${imgC}`, mime_type: 'image/png' }],
    },
    {
      step_index: 2,
      type: 'USER_INPUT',
      source: 'USER_EXPLICIT',
      status: 'DONE',
      created_at: '2026-12-31T00:00:02Z',
      content: '/compact', // compact command ignored
      media: [{ uri: `file://${imgC}`, mime_type: 'image/png' }],
    },
    {
      step_index: 3,
      type: 'GENERIC',
      status: 'DONE',
      created_at: '2026-12-31T00:00:03Z',
      content: 'tool result',
      media: [{ uri: `file://${imgC}`, mime_type: 'image/png' }],
    },
  ]

  const syncMap = indexMediaSteps(steps)
  const asyncMap = await indexMediaStepsAsync(steps)
  assert.deepEqual([...syncMap.keys()], [...asyncMap.keys()])
  assert.equal(syncMap.size, 2)

  for (const [id, ref] of syncMap) {
    const mapped = await stepsToItemsAsync(steps, { includeMedia: true, mediaItemId: id })
    assert.deepEqual(ref, mapped.media, `mismatch for ${id}`)
  }

  // Abort signal cancels indexMediaStepsAsync cleanly.
  const ac = new AbortController()
  ac.abort(new Error('stop'))
  await assert.rejects(() => indexMediaStepsAsync(steps, { signal: ac.signal }), /cancelled|aborted|stop/i)
})

test('transient full-transcript read failure falling back to compact never poisons imageMediaCache', async (t) => {
  const root = mkdtempSync(join(tmpdir(), 'agy-img-compact-fallback-'))
  t.after(() => rmSync(root, { recursive: true, force: true }))
  const agyDir = join(root, '.gemini', 'antigravity-cli')
  const rawId = '22222222-3333-4444-8555-666666666666'
  const brain = join(agyDir, 'brain', rawId)
  const logs = join(brain, '.system_generated', 'logs')
  mkdirSync(logs, { recursive: true })

  const oldImgPath = join(brain, 'old.png')
  const recentImgPath = join(brain, 'recent.png')
  writeFileSync(oldImgPath, PNGS[0])
  writeFileSync(recentImgPath, PNGS[1])

  const oldStep = {
    step_index: 0,
    type: 'USER_INPUT',
    source: 'USER_EXPLICIT',
    status: 'DONE',
    created_at: '2026-12-31T00:00:00.000Z',
    content: '<USER_REQUEST>\nold image\n</USER_REQUEST>',
    media: [{ uri: `file://${oldImgPath}`, mime_type: 'image/png' }],
  }
  const midStep = {
    step_index: 1,
    type: 'PLANNER_RESPONSE',
    status: 'DONE',
    created_at: '2026-12-31T00:00:01.000Z',
    content: 'acknowledged',
  }
  const recentStep = {
    step_index: 2,
    type: 'GENERIC',
    status: 'DONE',
    created_at: '2026-12-31T00:00:02.000Z',
    content: 'recent image output',
    media: [{ uri: `file://${recentImgPath}`, mime_type: 'image/png' }],
  }

  const fullFile = join(logs, 'transcript_full.jsonl')
  const compactFile = join(logs, 'transcript.jsonl')
  writeFileSync(fullFile, [oldStep, midStep, recentStep].map(line).join(''))
  // Compact transcript retains only the recent step and omits the older image.
  writeFileSync(compactFile, line(recentStep))

  const [oldItemId] = [...indexMediaSteps([oldStep]).keys()]
  const [recentItemId] = [...indexMediaSteps([recentStep], { stepOffset: 2 }).keys()]
  assert.ok(oldItemId && recentItemId)

  const node = await startFakeNode(t)
  const runtime = createAgyRuntime({
    agyBin: join(root, 'missing-agy'),
    socketPath: node.path,
    home: root,
    agyDir,
    watchPollMs: 60_000,
    log: () => {},
  })
  t.after(async () => {
    await runtime.stop()
  })
  runtime.start()
  await node.ready

  let failFull = true
  const origOpenAsync = fsPromises.open
  const origReadFileAsync = fsPromises.readFile
  const origOpenSync = fs.openSync
  const origReadFileSync = fs.readFileSync
  const transientErr = () => Object.assign(new Error('transient full transcript read error'), { code: 'EIO' })

  fsPromises.open = async function (path, ...rest) {
    if (failFull && path === fullFile) throw transientErr()
    return origOpenAsync.call(this, path, ...rest)
  }
  fsPromises.readFile = async function (path, ...rest) {
    if (failFull && path === fullFile) throw transientErr()
    return origReadFileAsync.call(this, path, ...rest)
  }
  fs.openSync = function (path, ...rest) {
    if (failFull && path === fullFile) throw transientErr()
    return origOpenSync.call(this, path, ...rest)
  }
  fs.readFileSync = function (path, ...rest) {
    if (failFull && path === fullFile) throw transientErr()
    return origReadFileSync.call(this, path, ...rest)
  }
  syncBuiltinESMExports()
  t.after(() => {
    fsPromises.open = origOpenAsync
    fsPromises.readFile = origReadFileAsync
    fs.openSync = origOpenSync
    fs.readFileSync = origReadFileSync
    syncBuiltinESMExports()
  })

  // 1. While full transcript fails transiently, requesting the recent image succeeds via compact fallback,
  //    but must NOT cache the incomplete compact index under transcript_full.jsonl's version key.
  const recentRes = await node.peer.call('session.image', {
    session_id: `agy-${rawId}`,
    item_id: recentItemId,
  })
  assert.equal(recentRes.mime, 'image/png')
  assert.equal(recentRes.data, PNGS[1].toString('base64'))

  // 2. While full transcript is still failing, requesting the older image returns not_found without caching.
  await assert.rejects(
    () => node.peer.call('session.image', { session_id: `agy-${rawId}`, item_id: oldItemId }),
    /not found/i,
  )

  // 3. Once the transient read failure clears, the next request must re-read transcript_full.jsonl
  //    and return the older image instead of hitting a poisoned compact cache entry.
  failFull = false
  const recovered = await node.peer.call('session.image', {
    session_id: `agy-${rawId}`,
    item_id: oldItemId,
  })
  assert.equal(recovered.mime, 'image/png')
  assert.equal(recovered.data, PNGS[0].toString('base64'))

  // 4. Now that the full transcript succeeded, subsequent reads hit the full media index cache with zero full reads.
  const meter = installReadMeter(t, fullFile)
  const cachedHit = await node.peer.call('session.image', {
    session_id: `agy-${rawId}`,
    item_id: oldItemId,
  })
  assert.equal(cachedHit.data, PNGS[0].toString('base64'))
  assert.equal(meter.opens, 0, `expected 0 transcript opens on cached full media hit, got ${meter.opens}`)
})
