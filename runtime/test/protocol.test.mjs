import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import os from 'node:os';
import { createRequire } from 'node:module';
import { buildSync } from 'esbuild';

const root = path.resolve(path.dirname(new URL(import.meta.url).pathname), '..', '..');
const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'hs2p-ts-test-'));
const out = path.join(tmp, 'main.cjs');
buildSync({
  entryPoints: [path.join(root, 'runtime/src/main.ts')],
  bundle: true,
  platform: 'node',
  format: 'cjs',
  outfile: out,
  target: 'node20',
  logLevel: 'silent',
});
const require = createRequire(import.meta.url);
const { run } = require(out);
const fixtures = JSON.parse(fs.readFileSync(path.join(root, 'protocol/fixtures.json'), 'utf8'));

for (const tc of fixtures) {
  test('protocol fixture: ' + tc.name, () => {
    const raw = JSON.parse(tc.json);
    const resp = JSON.parse(run(raw, 'test-bundle'));
    if (tc.valid) {
      assert.equal(resp.ok, true, JSON.stringify(resp));
      assert.equal(resp.requestId, raw.requestId);
      assert.equal(resp.bundleId, 'test-bundle');
      if (raw.args && raw.args.echo !== undefined) assert.equal(resp.data.echo, raw.args.echo);
    } else {
      assert.equal(resp.ok, false);
      assert.equal(resp.error.code, tc.expectCode);
    }
  });
}

test('reject non-finite and bundle mismatch and injection fields', () => {
  const nan = JSON.parse(run({ protocolVersion: 1, requestId: 'n1', op: 'probe', args: { value: NaN } }, 'b'));
  assert.equal(nan.ok, false);
  assert.equal(nan.error.code, 'INVALID_ARGUMENT');
  const bm = JSON.parse(run({ protocolVersion: 1, requestId: 'n2', op: 'probe', args: {}, bundleId: 'other' }, 'b'));
  assert.equal(bm.ok, false);
  assert.equal(bm.error.code, 'BUNDLE_MISMATCH');
  const extraMove = JSON.parse(run({ protocolVersion: 1, requestId: 'n3', op: 'windows.applyFrames', args: { moves: [{ id: 1, target: { x: 0, y: 0, w: 100, h: 100 }, shell: 'touch /tmp/x' }] } }, 'b'));
  assert.equal(extraMove.ok, false);
  assert.equal(extraMove.error.code, 'INVALID_ARGUMENT');
});

test('pure split geometry math matches contract', () => {
  const r = JSON.parse(run({ protocolVersion: 1, requestId: 'g1', op: 'geometry.splitRects', args: { x: 10, y: 30, w: 1001, h: 800, ratio: 0.55 } }, 'b'));
  assert.equal(r.ok, true);
  assert.deepEqual(r.data.left, { x: 10, y: 30, w: 551, h: 800 });
  assert.deepEqual(r.data.right, { x: 561, y: 30, w: 450, h: 800 });
});

test('preview open requires local PTY source and maps accepted=false to PREVIEW_REJECTED', () => {
  const rejected = JSON.parse(run({ protocolVersion: 1, requestId: 'p1', op: 'preview.bridge', args: { action: 'open', uri: 'file:///tmp/x.html' } }, 'b'));
  assert.equal(rejected.ok, false);
  assert.equal(rejected.error.code, 'INVALID_ARGUMENT');
  const traversal = JSON.parse(run({ protocolVersion: 1, requestId: 'p2', op: 'preview.bridge', args: { action: 'open', uri: 'file:///tmp/x.html', source: { tty: '/dev/ttys001/../x' } } }, 'b'));
  assert.equal(traversal.ok, false);
  assert.equal(traversal.error.code, 'INVALID_ARGUMENT');
  let seen = null;
  globalThis.__chromePreview = (payload) => { seen = payload; return { accepted: false, reason: '当前前台应用不是发起预览的终端' }; };
  try {
    const refused = JSON.parse(run({ protocolVersion: 1, requestId: 'p3', op: 'preview.bridge', args: { action: 'open', uri: 'file:///tmp/x.html', source: { tty: '/dev/ttys003' } } }, 'b'));
    assert.equal(refused.ok, false);
    assert.equal(refused.error.code, 'PREVIEW_REJECTED');
    assert.equal(seen.source.tty, '/dev/ttys003');
    globalThis.__chromePreview = () => ({ accepted: true, state: 'opening' });
    const ok = JSON.parse(run({ protocolVersion: 1, requestId: 'p4', op: 'preview.bridge', args: { action: 'status' } }, 'b'));
    assert.equal(ok.ok, true);
    assert.equal(ok.data.accepted, true);
  } finally {
    delete globalThis.__chromePreview;
  }
});
