#!/usr/bin/env python3
import json, os, shutil, subprocess, sys

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
BIN = os.path.join(ROOT, 'hs2-pilot')
CFG = os.path.join(os.path.expanduser('~'), 'Library', 'Application Support', 'hs2-pilot')
OUT = sys.argv[1] if len(sys.argv) > 1 else os.path.join(ROOT, 'artifacts/p3-e2e')
os.makedirs(OUT, exist_ok=True)
INSPECT = os.path.join(CFG, 'credentials', 'inspect.token')
trace = []

symbols = [
    'hs.window.allWindows', 'hs.window.forID', 'hs.window.focusedWindow', 'HSWindow.moveAndResize', 'HSWindow.focus',
    'hs.screen.all', 'hs.screen.main', 'hs.screen.spacesAvailable', 'hs.ipc.start', 'hs.ipc.isListening',
    'hs.notify.show', 'hs.notify.create', 'hs.hotkey.bind', 'hs.hotkey.assignable', 'hs.permissions.checkAccessibility',
    'hs.fs.exists', 'hs.timer.doAfter', 'HSWindow.toJSON', 'HSScreen.toJSON', 'hs.reload',
]

def cli(args):
    p = subprocess.run([BIN] + args + ['--token-file', INSPECT, '--json'], capture_output=True, text=True, timeout=20)
    trace.append({'args': args, 'exit': p.returncode})
    return p.returncode, json.loads(p.stdout)

def snapshot_tools():
    out = {}
    for name in ('inspect', 'layout'):
        tf = os.path.join(CFG, 'credentials', name + '.token')
        p = subprocess.run([os.path.join(ROOT, 'build/e2ehelper'), '-mode', 'call', '-tool', 'hs2_health', '-token-file', tf], capture_output=True, text=True)
        out[name] = json.loads(p.stdout)['tools']
    return out

before_tools = snapshot_tools()
idx = cli_index = subprocess.run([BIN, 'api', 'index', '--tools-dir', os.path.join(ROOT, 'tools'), '--json'], capture_output=True, text=True, timeout=60)
assert idx.returncode == 0, idx.stdout + idx.stderr

search_ok = inspect_ok = 0
per = []
for s in symbols:
    _, a = cli(['api', 'search', s, '--limit', '5'])
    _, b = cli(['api', 'inspect', s])
    ok1 = bool(a.get('results') and a['results'][0]['fullName'] == s)
    ok2 = b.get('found') is True and (b.get('symbol') or {}).get('fullName') == s
    search_ok += ok1
    inspect_ok += ok2
    per.append({'symbol': s, 'searchExact': ok1, 'inspectExact': ok2})

_, amb = cli(['api', 'inspect', 'start'])
_, missing = cli(['api', 'inspect', 'hs.definitelyMissingSymbolXYZ123'])
sch = json.load(open(os.path.join(CFG, 'api-schemas.json')))
cands = [e for e in sch['entries'] if e['status'] == 'candidate']
reviews = [e for e in sch['entries'] if e['status'] == 'needsReview']
checked5 = [{'symbol': e['symbol'], 'valid': e['schema']['type'] == 'object' and e['schema']['additionalProperties'] is False} for e in cands[:5]]
# Specific complex rejection examples (handles, callback, overload).
review_named = {}
for name in ('hs.window.forID', 'hs.notify.show', 'hs.hotkey.bind'):
    for e in reviews:
        if e['symbol'] == name:
            review_named[name] = e['reasons']

# T12 modified d.ts copy with complex overload -> diff reports signature change, tools unchanged.
prev_copy = '/tmp/hs2p-p3-prev-index.json'
mod_dts = '/tmp/hs2p-p3-mod-hammerspoon.d.ts'
shutil.copy2(os.path.join(CFG, 'api-index.json'), prev_copy)
shutil.copy2('/Applications/Hammerspoon 2.app/Contents/Resources/hammerspoon.d.ts', mod_dts)
with open(mod_dts, 'a') as f:
    f.write('\ndeclare namespace hs.ipc { function start(cb: (x: string) => void): void; }\n')
node_out = subprocess.run(['node', os.path.join(ROOT, 'tools/index-api.mjs'), '--dts', mod_dts, '--out', prev_copy, '--schemas-out', '/tmp/hs2p-p3-mod-sch.json'], capture_output=True, text=True, check=True)
diff = json.loads(node_out.stdout)['diff']
subprocess.run([BIN, 'api', 'index', '--tools-dir', os.path.join(ROOT, 'tools'), '--json'], capture_output=True, text=True, check=True)
after_tools = snapshot_tools()
for p in (prev_copy, mod_dts, '/tmp/hs2p-p3-mod-sch.json'):
    try:
        os.remove(p)
    except OSError:
        pass

res = {
    'search20Exact': search_ok, 'inspect20Exact': inspect_ok, 'perSymbol': per,
    'ambiguity': {'ambiguous': amb.get('ambiguous'), 'count': len(amb.get('candidates', []))},
    'missingFound': missing.get('found'), 'candidateSchemas': len(cands), 'needsReview': len(reviews),
    'checked5': checked5, 'complexRejectReasons': review_named,
    'T12_diff': diff, 'toolsAndPermissionsUnchanged': before_tools == after_tools,
}
res['pass'] = all([
    search_ok == 20 and inspect_ok == 20, amb.get('ambiguous') is True and len(amb.get('candidates', [])) >= 2,
    missing.get('found') is False, len(cands) >= 5, all(x['valid'] for x in checked5), len(review_named) == 3,
    diff and diff.get('changed') and 'hs.ipc.start' in diff.get('changedSignatures', []),
    res['toolsAndPermissionsUnchanged'],
])
json.dump(res, open(os.path.join(OUT, 'results.json'), 'w'), ensure_ascii=False, indent=2)
json.dump({'date': '2026-12-23', 'tool': 'typescript 5.9.3 Compiler API via node tools/index-api.mjs'}, open(os.path.join(OUT, 'environment.json'), 'w'), indent=2)
with open(os.path.join(OUT, 'trace.jsonl'), 'w') as f:
    for t in trace:
        f.write(json.dumps(t) + '\n')
print(json.dumps({k: v for k, v in res.items() if k != 'perSymbol'}, ensure_ascii=False, indent=2))
sys.exit(0 if res['pass'] else 1)
