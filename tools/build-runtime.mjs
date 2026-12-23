import crypto from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { execFileSync } from 'node:child_process';
import { fileURLToPath } from 'node:url';
import * as esbuild from 'esbuild';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const checkOnly = process.argv.includes('--check');

function sha256(buf) {
  return crypto.createHash('sha256').update(buf).digest('hex');
}

const dtsPath = path.join(root, 'runtime/types/hammerspoon.d.ts');
if (!fs.existsSync(dtsPath)) throw new Error('missing runtime/types/hammerspoon.d.ts');
const dts = fs.readFileSync(dtsPath);

execFileSync(path.join(root, 'node_modules/.bin/tsc'), ['--noEmit', '-p', path.join(root, 'tsconfig.json')], {
  cwd: root,
  stdio: 'inherit',
});

const result = await esbuild.build({
  entryPoints: [path.join(root, 'runtime/src/main.ts')],
  bundle: true,
  format: 'iife',
  globalName: '__hs2Pilot',
  platform: 'neutral',
  target: 'es2020',
  minify: true,
  write: false,
  legalComments: 'none',
  charset: 'utf8',
});
const pilotJs = result.outputFiles[0].text.trim();
if (/\r|\n/.test(pilotJs)) throw new Error('pilot.js is not a single line');
const bundleId = sha256(Buffer.from(pilotJs));

const srcFiles = fs.readdirSync(path.join(root, 'runtime/src')).filter(f => f.endsWith('.ts')).sort();
const hash = crypto.createHash('sha256');
for (const f of srcFiles) hash.update(f).update('\0').update(fs.readFileSync(path.join(root, 'runtime/src', f)));
const sourceDigest = hash.digest('hex');
const manifest = {
  protocolVersion: 1,
  bundleId,
  sourceDigest,
  dtsSha256: sha256(dts),
  dtsVersion: '2.0.0-rc.1 (build 1488)',
  builtWith: 'esbuild ' + esbuild.version,
  files: srcFiles.map(f => 'runtime/src/' + f),
};
const manifestText = JSON.stringify(manifest, null, 2) + '\n';
const notifyOut = await esbuild.build({
  stdin: {
    contents: `import { start } from './runtime/src/notify-module'; export function load(){ start(); return true; } export { start };`,
    resolveDir: root,
    loader: 'ts',
  },
  bundle: true,
  format: 'cjs',
  platform: 'neutral',
  target: 'es2020',
  minify: true,
  write: false,
  legalComments: 'none',
  charset: 'utf8',
});
const notifyModuleCode = notifyOut.outputFiles[0].text.trim();

const skillPath = path.join(root, 'skills/hs2-pilot/SKILL.md');
const skill = fs.readFileSync(skillPath);

if (checkOnly) {
  const existingJs = fs.readFileSync(path.join(root, 'internal/assets/pilot.js'), 'utf8');
  const existingManifest = fs.readFileSync(path.join(root, 'internal/assets/manifest.json'), 'utf8');
  const existingSkill = fs.readFileSync(path.join(root, 'internal/assets/SKILL.md'));
  if (existingJs !== pilotJs) throw new Error('internal/assets/pilot.js is stale; run make runtime');
  if (existingManifest !== manifestText) throw new Error('internal/assets/manifest.json is stale; run make runtime');
  if (!existingSkill.equals(skill)) throw new Error('internal/assets/SKILL.md is stale; run make runtime');
  const existingNotify = fs.readFileSync(path.join(root, 'internal/assets/notify-module.js'), 'utf8');
  if (existingNotify !== notifyModuleCode + '\n') throw new Error('internal/assets/notify-module.js is stale; run make runtime');
  console.log('runtime assets up to date: ' + bundleId);
} else {
  fs.writeFileSync(path.join(root, 'internal/assets/pilot.js'), pilotJs);
  fs.writeFileSync(path.join(root, 'internal/assets/manifest.json'), manifestText);
  fs.writeFileSync(path.join(root, 'internal/assets/SKILL.md'), skill);
  fs.writeFileSync(path.join(root, 'internal/assets/notify-module.js'), notifyModuleCode + '\n');
  fs.mkdirSync(path.join(root, 'build'), { recursive: true });
  fs.writeFileSync(path.join(root, 'build/pilot.js'), pilotJs);
  console.log('built bundleId=' + bundleId + ' bytes=' + Buffer.byteLength(pilotJs));
}
