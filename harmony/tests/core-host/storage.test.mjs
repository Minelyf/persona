// Exercise the generated ArkTS codecs through the registry behind the real NAPI binding, including a worker restart.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { existsSync, mkdtempSync, readFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { startCore, wire } from './host.mjs';

const scope = 'pairing/generation';
const launch = {
  machines_json: '[{"id":"machine"}]', sessions_json: '[ { "session": {"name":"one","name":"two"} } ]',
  interactions_json: '[]', assistant_json: '{}', managers_json: null, default_manager: 'manager',
  picked_json: null, picked_manager: 'picked', saved_at_unix: 100,
};

function sandbox(t) {
  const path = mkdtempSync(join(tmpdir(), 'core-arkts-'));
  t.after(() => rmSync(path, {recursive: true, force: true}));
  return path;
}

async function apply(core, handle, ...actions) {
  for (const action of actions) assert.equal(await core.coreDispatch(handle, wire.encodeAction(action)), true);
  assert.equal(await core.coreFlush(handle, 5000), true);
  const callbacks = core.takeCallbacks(handle);
  assert.deepEqual(callbacks.filter(cb => cb.kind === 'effect').map(cb => wire.decodeEffect(cb.bytes)), []);
  return callbacks.map(cb => Number(cb.version));
}

test('launch is scoped, throttled and drainable before sync; unpairing cancels pending writes', async t => {
  const path = sandbox(t);
  const core = startCore();
  const file = join(path, 'snapshot.bin');
  const first = await core.coreCreate(await core.coreConfig());
  const restore = {kind: 'restore_launch', scope};
  const save = {kind: 'save_launch', scope, snapshot: launch};
  const flush = {kind: 'flush_storage'};
  const drain = async handle => wire.decodeLaunchPatch(await core.coreDrainLaunch(handle, scope));
  const [miss] = await apply(core, first, {kind: 'add_scope', id: scope, path}, restore);
  assert.ok(miss > 0);
  assert.deepEqual(await drain(first), {version: miss, snapshot: null});
  await apply(core, first, {kind: 'tick', now_unix: 100}, save, {kind: 'tick', now_unix: 101});
  assert.equal(existsSync(file), false);
  await apply(core, first, {kind: 'tick', now_unix: 102});
  assert.equal(readFileSync(file).subarray(0, 9).toString(), 'PCACHE01\x01');
  const newer = {...launch, machines_json: '[]'};
  await apply(core, first, {...save, snapshot: newer}, {kind: 'tick', now_unix: 103}, flush);
  await apply(core, first, save, {kind: 'remove_scope', id: scope}, flush);
  await core.coreClose(first);
  const second = await core.coreCreate(wire.encodeCoreConfig({scopes: [{id: scope, path}]}));
  const [hit] = await apply(core, second, restore);
  assert.ok(hit > 0);
  assert.deepEqual(await drain(second), {version: hit, snapshot: {...newer, saved_at_unix: 103}});
  assert.deepEqual(await drain(second), {version: 0, snapshot: null});
  await core.coreClose(second);
  await assert.rejects(core.coreDrainLaunch(second, scope), /core is closed/);
  await core.end();
});

test('every iOS tail and repeated-key item survives a registry restart as original bytes', async t => {
  const path = sandbox(t);
  const core = startCore();
  const config = wire.encodeCoreConfig({scopes: [{id: scope, path}]});
  const corpus = JSON.parse(readFileSync(new URL('../../../spec/fixtures/cache-window/tails.json', import.meta.url), 'utf8'));
  assert.equal(corpus.version, 1);
  assert.equal(corpus.cases.length, 7);
  const cases = corpus.cases.map(({name, items, expected_ids, has_more}) => ({
    chat: `${scope}|machine/${name}`, items: JSON.stringify(items), has_more,
    expected: expected_ids.map(id => [id, JSON.stringify(items.find(item => item.id === id))]),
  }));
  const raw = '{ "id":"first", "id":0, "seq":1, "role":"assistant", "kind":"text" }';
  cases.push({chat: `${scope}|machine/duplicate`, items: `[${raw}]`, has_more: false, expected: [['first', raw]]});
  const first = await core.coreCreate(config);
  for (const {chat, items} of cases) {
    const batch = {items_json: items, history: 'history', from_seq: null, to_seq: 12, committed_to_seq: null,
      backlog: true, has_more: false, more_after: false};
    await apply(core, first, {kind: 'open_chat_stored', chat}, {kind: 'chat', chat, event: {kind: 'latest', batch}},
      {kind: 'close_chat', chat});
  }
  await core.coreClose(first);
  const second = await core.coreCreate(config);
  for (const {chat, expected, has_more} of cases) {
    const versions = await apply(core, second, {kind: 'open_chat_stored', chat});
    const patch = wire.decodeChatPatch(await core.coreDrain(second, chat));
    assert.deepEqual(versions, [patch.version]);
    assert.deepEqual(patch.ops, expected.map(([id, json], index) => ({kind: 'insert', index, id, json})), chat);
    assert.equal(patch.has_more, has_more, chat);
    assert.equal(patch.history, 'history');
    assert.equal(patch.covered, 12);
    assert.equal(patch.loaded_once, true);
    assert.equal(patch.verified, false);
  }
  await core.coreClose(second);
  await core.end();
});
