import fs from 'node:fs';
import path from 'node:path';
import crypto from 'node:crypto';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const ts = require('typescript');

function argValue(flag, fallback) {
  const i = process.argv.indexOf(flag);
  if (i !== -1 && i + 1 < process.argv.length) return process.argv[i + 1];
  return fallback;
}

const root = path.resolve(path.dirname(new URL(import.meta.url).pathname), '..');
const dts = path.resolve(argValue('--dts', path.join(root, 'runtime/types/hammerspoon.d.ts')));
const out = path.resolve(argValue('--out', path.join(root, 'build/api-index.json')));
const schemasOut = path.resolve(argValue('--schemas-out', out + '.schemas.json'));
const diffOut = argValue('--diff-out', '');

if (!fs.existsSync(dts)) {
  console.error(JSON.stringify({ ok: false, code: 'DTS_MISSING', message: 'declaration file not found: ' + dts }));
  process.exit(1);
}

const sourceText = fs.readFileSync(dts, 'utf8');
const dtsSha256 = crypto.createHash('sha256').update(sourceText).digest('hex');
const program = ts.createProgram([dts], { target: ts.ScriptTarget.ES2022, skipLibCheck: true, strict: true, noEmit: true });
const checker = program.getTypeChecker();
const sf = program.getSourceFile(dts);

function docOf(node, nameNode) {
  try {
    const sym = checker.getSymbolAtLocation(nameNode || node);
    if (sym) return ts.displayPartsToString(sym.getDocumentationComment(checker)).trim();
  } catch (_) {}
  return '';
}

function paramDoc(node, name) {
  try {
    const sigs = checker.getSignatureFromDeclaration(node);
    if (!sigs) return '';
    const p = sigs.parameters.find(sp => sp.name === name);
    return p ? ts.displayPartsToString(p.getDocumentationComment(checker)).trim() : '';
  } catch (_) {
    return '';
  }
}

function lineOf(node) {
  return sf.getLineAndCharacterOfPosition(node.getStart(sf)).line + 1;
}

const byFullName = new Map();

function addSymbol(fullName, shortName, namespace, kind, node, signature) {
  let e = byFullName.get(fullName);
  if (!e) {
    e = {
      fullName,
      shortName,
      namespace,
      kind,
      doc: docOf(node, node.name || node),
      line: lineOf(node),
      file: path.basename(dts),
      signatures: [],
      overloadCount: 0,
    };
    byFullName.set(fullName, e);
  }
  if (kind === 'function' || kind === 'method') {
    if (signature && !e.signatures.some(s => s.signatureText === signature.signatureText)) {
      e.signatures.push(signature);
    }
  }
  if (kind !== 'function' && kind !== 'method' && signature) {
    e.signatures.push(signature);
  }
  e.overloadCount = (kind === 'function' || kind === 'method') ? e.signatures.length : e.signatures.length;
}

function functionSig(node) {
  const params = node.parameters.map(p => {
    const name = p.name.getText(sf).replace(/^\.\.\./, '');
    const typeNode = p.type ? p.type.getText(sf) : checker.typeToString(checker.getTypeAtLocation(p));
    const optional = !!p.questionToken || !!p.initializer || typeNode.includes('undefined');
    return { name, type: typeNode, optional, doc: paramDoc(node, name) };
  });
  const ret = node.type ? node.type.getText(sf) : checker.typeToString(checker.getSignatureFromDeclaration(node) ? checker.getReturnTypeOfSignature(checker.getSignatureFromDeclaration(node)) : checker.getTypeAtLocation(node));
  return {
    params,
    returnType: ret,
    doc: docOf(node, node.name),
    signatureText: (node.name ? node.name.getText(sf) : '') + '(' + params.map(p => (p.optional ? '?' : '') + p.name + ': ' + p.type).join(', ') + ') => ' + ret,
  };
}

function visitStatements(statements, prefix) {
  for (const st of statements) {
    if (ts.isModuleDeclaration(st) && st.body) {
      const nsPart = st.name.getText(sf);
      const ns = prefix ? prefix + '.' + nsPart : nsPart;
      if (ts.isModuleBlock(st.body)) visitStatements(st.body.statements, ns);
      else if (ts.isModuleDeclaration(st.body)) visitStatements([st.body], ns);
    } else if (prefix && ts.isFunctionDeclaration(st) && st.name) {
      const sn = st.name.getText(sf);
      addSymbol(prefix + '.' + sn, sn, prefix, 'function', st, functionSig(st));
    } else if (prefix && ts.isVariableStatement(st)) {
      for (const d of st.declarationList.declarations) {
        const sn = d.name.getText(sf);
        const typ = d.type ? d.type.getText(sf) : checker.typeToString(checker.getTypeAtLocation(d));
        addSymbol(prefix + '.' + sn, sn, prefix, 'property', d, { params: [], returnType: typ, doc: docOf(d, d.name), signatureText: prefix + '.' + sn + ': ' + typ });
      }
    } else if (prefix && (ts.isInterfaceDeclaration(st) || ts.isTypeAliasDeclaration(st))) {
      const sn = st.name.getText(sf);
      addSymbol(prefix + '.' + sn, sn, prefix, ts.isInterfaceDeclaration(st) ? 'interface' : 'type', st, { params: [], returnType: prefix + '.' + sn, doc: docOf(st, st.name), signatureText: st.getText(sf).slice(0, 500) });
    } else if (!prefix && ts.isClassDeclaration(st) && st.name) {
      const cls = st.name.getText(sf);
      addSymbol(cls, cls, '', 'class', st, { params: [], returnType: cls, doc: docOf(st, st.name), signatureText: 'class ' + cls });
      for (const m of st.members) {
        if (ts.isMethodDeclaration(m) && m.name) {
          const sn = m.name.getText(sf);
          addSymbol(cls + '.' + sn, sn, cls, 'method', m, functionSig(m));
        } else if ((ts.isPropertyDeclaration(m) || ts.isGetAccessorDeclaration(m)) && m.name) {
          const sn = m.name.getText(sf);
          const typ = ts.isPropertyDeclaration(m) && m.type ? m.type.getText(sf) : checker.typeToString(checker.getTypeAtLocation(m));
          addSymbol(cls + '.' + sn, sn, cls, 'property', m, { params: [], returnType: typ, doc: docOf(m, m.name), signatureText: cls + '.' + sn + ': ' + typ });
        }
      }
    } else if (!prefix && (ts.isInterfaceDeclaration(st) || ts.isTypeAliasDeclaration(st))) {
      const sn = st.name.getText(sf);
      addSymbol(sn, sn, '', ts.isInterfaceDeclaration(st) ? 'interface' : 'type', st, { params: [], returnType: sn, doc: docOf(st, st.name), signatureText: st.getText(sf).slice(0, 500) });
    }
  }
}
visitStatements(sf.statements, '');

const symbols = [...byFullName.values()].sort((a, b) => a.fullName.localeCompare(b.fullName));
const index = {
  version: 1,
  dtsPath: dts,
  dtsSha256,
  dtsBytes: Buffer.byteLength(sourceText),
  generatedAt: new Date().toISOString(),
  symbolCount: symbols.length,
  symbols,
};

const whitelist = [
  'hs.screen.all', 'hs.screen.main', 'hs.screen.primary', 'hs.window.focusedWindow',
  'hs.window.allWindows', 'hs.window.visibleWindows', 'hs.window.forID', 'hs.window.spacesForID',
  'hs.ipc.start', 'hs.ipc.stop', 'hs.ipc.installBinary', 'hs.ipc.uninstallBinary',
  'hs.ipc.isBinaryInstalled', 'hs.permissions.checkAccessibility', 'hs.permissions.checkScreenRecording',
  'hs.permissions.checkNotifications', 'hs.notify.show', 'hs.hotkey.bind', 'hs.window.moveToScreen',
  'hs.window.moveToLeftHalf', 'hs.fs.exists', 'hs.fs.isFile',
];

function simpleParamType(t) {
  const clean = t.replace(/\s+/g, '');
  return clean === 'string' || clean === 'number' || clean === 'boolean';
}

function simpleReturnType(t) {
  const clean = t.replace(/\s+/g, '');
  return clean === 'string' || clean === 'number' || clean === 'boolean' || clean === 'void' || clean === 'boolean';
}

function analyzeSchema(entry) {
  const reasons = [];
  if (!entry) return { status: 'needsReview', reasons: ['symbol_not_found'] };
  if (entry.signatures.length !== 1) reasons.push('overload');
  const sig = entry.signatures[0];
  if (sig) {
    for (const p of sig.params) {
      if (!simpleParamType(p.type)) { reasons.push(/=>|Function\(/.test(p.type) ? ('callback_param:' + p.name) : ('complex_param_type:' + p.name)); }
      else if (p.optional) reasons.push('optional_param:' + p.name);
    }
    if (!simpleReturnType(sig.returnType)) {
      if (/=>|Function/.test(sig.returnType)) reasons.push('callback_type');
      else reasons.push('object_handle_or_complex_return:' + sig.returnType.slice(0, 60));
    }
  }
  return { status: reasons.length === 0 ? 'candidate' : 'needsReview', reasons };
}

const schemas = whitelist.map(name => {
  const e = byFullName.get(name);
  const a = analyzeSchema(e);
  const outItem = { symbol: name, status: a.status, reasons: a.reasons };
  if (a.status === 'candidate' && e) {
    const sig = e.signatures[0];
    const props = {};
    const req = [];
    for (const p of sig.params) {
      props[p.name] = { type: p.type };
      if (!p.optional) req.push(p.name);
    }
    outItem.schema = { type: 'object', properties: props, additionalProperties: false };
    if (req.length) outItem.schema.required = req;
    outItem.returnType = sig.returnType;
  }
  return outItem;
});

let diff = null;
if (fs.existsSync(out)) {
  try {
    const prev = JSON.parse(fs.readFileSync(out, 'utf8'));
    if (prev.dtsSha256 !== dtsSha256) {
      const prevMap = new Map(prev.symbols.map(s => [s.fullName, s]));
      const added = symbols.filter(s => !prevMap.has(s.fullName)).map(s => s.fullName);
      const removed = prev.symbols.filter(s => !byFullName.has(s.fullName)).map(s => s.fullName);
      const changed = symbols.filter(s => {
        const p = prevMap.get(s.fullName);
        return p && JSON.stringify(p.signatures) !== JSON.stringify(s.signatures);
      }).map(s => s.fullName);
      diff = { changed: true, previousSha256: prev.dtsSha256, currentSha256: dtsSha256, added, removed, changedSignatures: changed };
    } else {
      diff = { changed: false, currentSha256: dtsSha256 };
    }
  } catch (_) {
    diff = { changed: true, reason: 'previous index unreadable' };
  }
}

fs.mkdirSync(path.dirname(out), { recursive: true });
fs.writeFileSync(out, JSON.stringify(index, null, 2) + '\n');
fs.writeFileSync(schemasOut, JSON.stringify({ dtsSha256, generatedAt: index.generatedAt, reviewPolicy: 'manual whitelist, simple primitives only; public tools still use reviewed Go types and permissions', entries: schemas }, null, 2) + '\n');
if (diffOut) fs.writeFileSync(diffOut, JSON.stringify(diff, null, 2) + '\n');

console.log(JSON.stringify({
  ok: true, dts, dtsSha256, symbols: symbols.length,
  candidateSchemas: schemas.filter(s => s.status === 'candidate').map(s => s.symbol),
  needsReviewSchemas: schemas.filter(s => s.status === 'needsReview').map(s => s.symbol),
  diff,
}));
