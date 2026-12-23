import fs from 'node:fs';
import path from 'node:path';
import { createRequire } from 'node:module';
import { execFileSync } from 'node:child_process';

const require = createRequire(import.meta.url);
const esbuild = require('esbuild');

function opt(name, fallback) {
  const i = process.argv.indexOf(name);
  return i !== -1 && i + 1 < process.argv.length ? process.argv[i + 1] : fallback;
}

const root = path.resolve(path.dirname(new URL(import.meta.url).pathname), '..');
const entry = path.resolve(opt('--entry', path.join(root, 'examples/test-config/src/bundle.ts')));
const out = path.resolve(opt('--out', path.join(root, 'build/dev/dist/bundle.js')));
const buildId = opt('--build-id', 'b' + Date.now().toString(36));

try {
  // Real TypeScript type check before bundling: esbuild alone strips types and would accept type errors.
  const tsconfigPath = path.join(path.dirname(out), `.tsconfig-check-${process.pid}.json`);
  const repoTsconfig = path.join(root, 'tsconfig.json');
  const dtsPath = path.join(root, 'runtime/types/hammerspoon.d.ts');
  fs.mkdirSync(path.dirname(out), { recursive: true });
  fs.writeFileSync(tsconfigPath, JSON.stringify({
    compilerOptions: {
      target: 'ES2020', module: 'ESNext', moduleResolution: 'bundler', lib: ['ES2020'],
      types: [], strict: true, noEmit: true, skipLibCheck: false, forceConsistentCasingInFileNames: true,
    },
    files: [dtsPath, entry],
  }));
  try {
    execFileSync(path.join(root, 'node_modules/.bin/tsc'), ['--noEmit', '-p', tsconfigPath], { cwd: root, stdio: ['ignore', 'pipe', 'pipe'] });
  } catch (err) {
    const detail = (err.stdout ? err.stdout.toString() : '') + (err.stderr ? err.stderr.toString() : '');
    const e = new Error('tsc type check failed: ' + detail.slice(0, 800));
    e.tsDetail = detail.slice(0, 800);
    throw e;
  } finally {
    fs.rmSync(tsconfigPath, { force: true });
  }

  const r = await esbuild.build({
    entryPoints: [entry],
    bundle: true,
    format: 'cjs',
    platform: 'neutral',
    target: 'es2020',
    minify: true,
    write: false,
    legalComments: 'none',
    define: { __HS2PILOT_BUILD_ID__: JSON.stringify(buildId) },
  });
  const code = r.outputFiles[0].text;
  // Syntax check the exact output before touching the destination file.
  const tmp = out + '.tmp-' + process.pid + '.js';
  fs.mkdirSync(path.dirname(out), { recursive: true });
  fs.writeFileSync(tmp, code, { mode: 0o600 });
  try {
    execFileSync(process.execPath, ['--check', tmp], { stdio: ['ignore', 'pipe', 'pipe'] });
  } catch (err) {
    fs.rmSync(tmp, { force: true });
    throw err;
  }
  fs.renameSync(tmp, out);
  console.log(JSON.stringify({ ok: true, buildId, out, bytes: Buffer.byteLength(code) }));
} catch (err) {
  console.error(JSON.stringify({ ok: false, code: 'CONFIG_BUILD_FAILED', buildId, message: String(err.message || err).slice(0, 1000) }));
  process.exit(1);
}
