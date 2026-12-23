import fs from 'node:fs';
import path from 'node:path';
import crypto from 'node:crypto';
import { createRequire } from 'node:module';
import { execFileSync } from 'node:child_process';

const require = createRequire(import.meta.url);
const esbuild = require('esbuild');
const ts = require('typescript');

function opt(name, fallback) {
  const i = process.argv.indexOf(name);
  return i !== -1 && i + 1 < process.argv.length ? process.argv[i + 1] : fallback;
}

const root = path.resolve(path.dirname(new URL(import.meta.url).pathname), '..');
const entry = path.resolve(opt('--entry', path.join(root, 'examples/test-config/src/bundle.ts')));
const out = path.resolve(opt('--out', path.join(root, 'build/dev/dist/bundle.js')));
const buildId = opt('--build-id', 'b' + Date.now().toString(36));
const rawProjectDir = path.resolve(opt('--project-dir', path.dirname(path.dirname(entry))));
let projectDir = rawProjectDir;
try { projectDir = fs.realpathSync(rawProjectDir); } catch (_) {}

function relName(f) {
  let abs = path.resolve(f);
  try { abs = fs.realpathSync(abs); } catch (_) {}
  const rel = path.relative(projectDir, abs);
  if (rel && !rel.startsWith('..') && !path.isAbsolute(rel)) return rel.split(path.sep).join('/');
  return path.basename(abs);
}

function fail(stage, message, diagnostics) {
  process.stdout.write(JSON.stringify({
    ok: false, code: 'CONFIG_BUILD_FAILED', buildId, entry: relName(entry), stage,
    message: String(message || 'build failed').slice(0, 500),
    diagnostics: (diagnostics || []).slice(0, 50),
    deployed: false,
  }) + '\n');
  process.exit(1);
}

try {
  const dtsPath = path.join(root, 'runtime/types/hammerspoon.d.ts');
  const dtsSha256 = crypto.createHash('sha256').update(fs.readFileSync(dtsPath)).digest('hex');
  const tsOpts = {
    target: ts.ScriptTarget.ES2020, module: ts.ModuleKind.ESNext, moduleResolution: ts.ModuleResolutionKind.Bundler,
    lib: ['lib.es2020.d.ts'], types: [], strict: true, noEmit: true, skipLibCheck: false, forceConsistentCasingInFileNames: true,
  };
  const program = ts.createProgram([dtsPath, entry], tsOpts);
  const pre = ts.getPreEmitDiagnostics(program).slice(0, 100);
  if (pre.length > 0) {
    const diagnostics = pre.map(d => {
      let file = d.file ? relName(d.file.fileName) : relName(entry);
      let line = 1, column = 1;
      if (d.file && typeof d.start === 'number') {
        const pos = d.file.getLineAndCharacterOfPosition(d.start);
        line = pos.line + 1;
        column = pos.character + 1;
      }
      return {
        file, line, column, code: 'TS' + d.code,
        message: ts.flattenDiagnosticMessageText(d.messageText, '\n').slice(0, 300),
        stage: 'typecheck',
      };
    });
    fail('typecheck', 'tsc type check failed with ' + diagnostics.length + ' diagnostic(s)', diagnostics);
  }

  const r = await esbuild.build({
    entryPoints: [entry],
    outfile: out,
    bundle: true,
    format: 'cjs',
    platform: 'neutral',
    target: 'es2020',
    minify: true,
    sourcemap: true,
    write: false,
    legalComments: 'none',
    define: { __HS2PILOT_BUILD_ID__: JSON.stringify(buildId) },
  });
  const jsFile = r.outputFiles.find(f => f.path.endsWith('.js'));
  const mapFile = r.outputFiles.find(f => f.path.endsWith('.js.map'));
  const code = jsFile.text;
  let mapText = mapFile ? mapFile.text : '';
  if (mapText) {
    const mapObj = JSON.parse(mapText);
    if (Array.isArray(mapObj.sources)) {
      mapObj.sources = mapObj.sources.map(s => {
        const cands = [path.resolve(path.dirname(out), s), path.resolve(projectDir, s), path.resolve(root, s)];
        const hit = cands.find(c => fs.existsSync(c)) || cands[0];
        return relName(hit);
      });
    }
    delete mapObj.sourceRoot;
    mapText = JSON.stringify(mapObj);
  }

  fs.mkdirSync(path.dirname(out), { recursive: true });
  const tmp = out + '.tmp-' + process.pid + '.js';
  fs.writeFileSync(tmp, code, { mode: 0o600 });
  try {
    execFileSync(process.execPath, ['--check', tmp], { stdio: ['ignore', 'pipe', 'pipe'] });
  } catch (err) {
    fs.rmSync(tmp, { force: true });
    fail('syntax', 'node --check syntax validation failed', [{
      file: relName(entry), line: 1, column: 1, code: 'JS_SYNTAX',
      message: String(err.stderr || err.message || err).slice(0, 300), stage: 'syntax',
    }]);
  }
  const tmpMap = out + '.tmp-' + process.pid + '.map';
  if (mapText) {
    fs.writeFileSync(tmpMap, mapText, { mode: 0o600 });
    fs.renameSync(tmpMap, out + '.map');
  } else {
    try { fs.rmSync(out + '.map', { force: true }); } catch (_) {}
  }
  fs.renameSync(tmp, out);
  process.stdout.write(JSON.stringify({
    ok: true, buildId, entry: relName(entry), out, candidatePath: out,
    bytes: Buffer.byteLength(code), dtsSha256, sourceMap: !!mapText,
    diagnostics: [], deployed: false,
  }) + '\n');
} catch (err) {
  fail('bundle', String(err && err.message || err), [{
    file: relName(entry), line: 1, column: 1, code: 'BUILD_ERROR',
    message: String(err && err.message || err).slice(0, 300), stage: 'bundle',
  }]);
}
