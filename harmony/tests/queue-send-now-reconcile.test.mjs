// Send now on a queue the hub no longer holds (#33727): the refusal still shows, and the sessions are read again so the
// phantom queued rows clear instead of staying pinned under the error. Runs the real runConversationQueueSendNow.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { stripTypeScriptTypes } from 'node:module';

const source = readFileSync(new URL('../entry/src/main/ets/components/ConversationControllers.ets', import.meta.url), 'utf8');
const start = source.indexOf('export async function runConversationQueueSendNow(');
assert.ok(start >= 0, 'missing runConversationQueueSendNow in ConversationControllers.ets');
const body = source.slice(start + 'export '.length, source.indexOf('\n}', start) + 2);

class HttpFailure extends Error {
  constructor(status, code) {
    super(code);
    this.status = status;
    this.code = code;
  }
}

function harness(failure) {
  const toasts = [], reported = [], calls = [];
  let refreshes = 0, generation = 1;
  const owner = {
    error: '',
    connectionGeneration: () => generation,
    scope: () => 'hub',
    target: () => 'mac/agent',
    repo: () => ({
      async call(path, method) {
        calls.push(method + ' ' + path);
        if (failure) throw failure;
        return {};
      },
    }),
    reportError(error) { reported.push(error); this.error = error.code || error.message; },
    async refresh() { refreshes++; },
  };
  const env = {
    HttpFailure,
    tr: key => key,
    toastCenter: { error(msg) { toasts.push(msg); } },
  };
  const run = new Function(...Object.keys(env), stripTypeScriptTypes(body) + '\nreturn runConversationQueueSendNow;')(...Object.values(env));
  let busy = '';
  const send = (current = () => true) => run(owner, { machine: 'mac', session: 'agent' }, 'mac/agent',
    () => busy, v => { busy = v; }, (gen, scope, target) => gen === generation && current(scope, target));
  return {
    send, toasts, reported, calls,
    get refreshes() { return refreshes; },
    get busy() { return busy; },
    advance() { generation++; },
  };
}

for (const code of ['nothing_queued', 'send_now_unrecognized']) {
  test(`send now refused with ${code} reads the sessions again and still says why`, async () => {
    const h = harness(new HttpFailure(409, code));
    await h.send();
    assert.deepEqual(h.calls, ['POST /api/v1/sessions/mac/agent/queue/send-now']);
    assert.equal(h.reported.length, 1);
    assert.deepEqual(h.toasts, [code]);
    assert.equal(h.refreshes, 1, 'the stale queue is reconciled from the hub');
    assert.equal(h.busy, '');
  });
}

test('send now that succeeds refreshes once; other refusals do not refresh', async () => {
  const ok = harness();
  await ok.send();
  assert.equal(ok.refreshes, 1);
  assert.deepEqual(ok.toasts, []);

  const offline = harness(new HttpFailure(409, 'node_outdated'));
  await offline.send();
  assert.equal(offline.refreshes, 0);
  assert.deepEqual(offline.toasts, ['node_outdated']);

  const broken = harness(new Error('network'));
  await broken.send();
  assert.equal(broken.refreshes, 0);
});

test('a nothing_queued answer for a conversation no longer shown refreshes nothing', async () => {
  const h = harness(new HttpFailure(409, 'nothing_queued'));
  await h.send((_scope, target) => target !== 'mac/agent');
  assert.equal(h.refreshes, 0);
  assert.deepEqual(h.toasts, []);
});
