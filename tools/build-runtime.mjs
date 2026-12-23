import crypto from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import os from 'node:os';
import { createRequire } from 'node:module';
import { execFileSync } from 'node:child_process';
import { fileURLToPath } from 'node:url';
import * as esbuild from 'esbuild';

const require = createRequire(import.meta.url);
const ts = require('typescript');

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

const tsCheckOpts = {
  target: ts.ScriptTarget.ES2020, module: ts.ModuleKind.ESNext, moduleResolution: ts.ModuleResolutionKind.Bundler,
  lib: ['lib.es2020.d.ts'], types: [], strict: true, noEmit: true, skipLibCheck: false, forceConsistentCasingInFileNames: true,
};
function typecheckFiles(files, label) {
  const program = ts.createProgram(files, tsCheckOpts);
  const pre = ts.getPreEmitDiagnostics(program);
  if (pre.length) {
    const details = pre.slice(0, 10).map(d => {
      const pos = d.file && typeof d.start === 'number' ? d.file.getLineAndCharacterOfPosition(d.start) : { line: 0, character: 0 };
      return (d.file ? d.file.fileName : label) + ':' + (pos.line + 1) + ':' + (pos.character + 1) + ' TS' + d.code + ' ' + ts.flattenDiagnosticMessageText(d.messageText, '\n');
    }).join('\n');
    throw new Error(label + ' type check failed against local hammerspoon.d.ts:\n' + details);
  }
}
// Also verify example test bundle and its SDK stay type-clean against local d.ts.
typecheckFiles([dtsPath, path.join(root, 'examples/test-config/src/bundle.ts')], 'examples/test-config/src/bundle.ts');

const templatesRoot = path.join(root, 'examples/templates');
const expectedTemplateNames = ['hotkey-focus', 'split-layout', 'application-watcher', 'window-watcher', 'timer'];
const dtsText = dts.toString('utf8');
const dtsSha256Hex = sha256(dts);
const builtTemplates = {};
for (const name of expectedTemplateNames) {
  const tDir = path.join(templatesRoot, name);
  const meta = JSON.parse(fs.readFileSync(path.join(tDir, 'template.json'), 'utf8'));
  const code = fs.readFileSync(path.join(tDir, 'code.ts'), 'utf8');
  if (meta.name !== name || !meta.purpose || !meta.registration || !meta.cleanup || !Array.isArray(meta.verify) || !Array.isArray(meta.apis) || !meta.apis.length) {
    throw new Error('template metadata incomplete or name mismatch: ' + name);
  }
  const codePath = path.join(tDir, 'code.ts');
  typecheckFiles([dtsPath, codePath], 'template ' + name);
  for (const sym of meta.apis) {
    const leaf = String(sym).split('.').pop();
    const re = new RegExp('\\b' + leaf.replace(/[.*+?^${}()|[\]\\]/g, '\\$&') + '\\b');
    if (!re.test(dtsText) || !re.test(code)) {
      throw new Error('template ' + name + ' listed API ' + sym + ' not found in both d.ts and code');
    }
  }
  builtTemplates[name] = {
    ...meta,
    uri: 'hs2://templates/' + name,
    code,
    dtsVersion: manifest.dtsVersion,
    dtsSha256: dtsSha256Hex,
  };
}
const templatesDocText = JSON.stringify({ dtsVersion: manifest.dtsVersion, dtsSha256: dtsSha256Hex, templates: builtTemplates }, null, 2) + '\n';

if (checkOnly) {
  const existingJs = fs.readFileSync(path.join(root, 'internal/assets/pilot.js'), 'utf8');
  const existingManifest = fs.readFileSync(path.join(root, 'internal/assets/manifest.json'), 'utf8');
  const existingSkill = fs.readFileSync(path.join(root, 'internal/assets/SKILL.md'));
  if (existingJs !== pilotJs) throw new Error('internal/assets/pilot.js is stale; run make runtime');
  if (existingManifest !== manifestText) throw new Error('internal/assets/manifest.json is stale; run make runtime');
  if (!existingSkill.equals(skill)) throw new Error('internal/assets/SKILL.md is stale; run make runtime');
  const existingNotify = fs.readFileSync(path.join(root, 'internal/assets/notify-module.js'), 'utf8');
  if (existingNotify !== notifyModuleCode + '\n') throw new Error('internal/assets/notify-module.js is stale; run make runtime');
  const existingTemplates = fs.readFileSync(path.join(root, 'internal/assets/templates.json'), 'utf8');
  if (existingTemplates !== templatesDocText) throw new Error('internal/assets/templates.json is stale; run make runtime');
  console.log('runtime assets up to date: ' + bundleId);
} else {
  fs.writeFileSync(path.join(root, 'internal/assets/pilot.js'), pilotJs);
  fs.writeFileSync(path.join(root, 'internal/assets/manifest.json'), manifestText);
  fs.writeFileSync(path.join(root, 'internal/assets/SKILL.md'), skill);
  fs.writeFileSync(path.join(root, 'internal/assets/notify-module.js'), notifyModuleCode + '\n');
  fs.writeFileSync(path.join(root, 'internal/assets/templates.json'), templatesDocText);
  fs.mkdirSync(path.join(root, 'build'), { recursive: true });
  fs.writeFileSync(path.join(root, 'build/pilot.js'), pilotJs);
  console.log('built bundleId=' + bundleId + ' bytes=' + Buffer.byteLength(pilotJs));
}
