#!/usr/bin/env python3
"""P0 real HS2 probe: transport benchmarks, 30x 42 gate, T02 data safety, reload and App-offline behavior."""
import datetime, json, os, platform, shutil, subprocess, sys, time, uuid

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
OUT = sys.argv[1] if len(sys.argv) > 1 else os.path.join(ROOT, 'artifacts/p0-probe')
os.makedirs(OUT, exist_ok=True)
BIN = os.path.join(ROOT, 'hs2-pilot')

# Ensure built pilot.js is fresh for bridge experiments.
subprocess.run(['node', 'tools/build-runtime.mjs'], cwd=ROOT, check=True, capture_output=True)
bundle = open(os.path.join(ROOT, 'internal/assets/pilot.js')).read()
manifest = json.load(open(os.path.join(ROOT, 'internal/assets/manifest.json')))
bid = manifest['bundleId']
hs2 = os.environ.get('HS2_BIN') or shutil.which('hs2') or '/opt/homebrew/bin/hs2'

def wrapper(req):
    raw = json.dumps(req, ensure_ascii=False, separators=(',', ':'))
    lit = json.dumps(raw, ensure_ascii=True).replace('\u2028', '\\u2028').replace('\u2029', '\\u2029')
    return f'(function(){{{bundle};return __hs2Pilot.run(JSON.parse({lit}),{json.dumps(bid)});}})()'

def run(inp, timeout=5):
    t0 = time.perf_counter()
    p = subprocess.Popen([hs2, '--no-prompt'], stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
    out, err = p.communicate(inp, timeout=timeout)
    return p.returncode, out, err, round((time.perf_counter() - t0) * 1000, 3)

def pct(xs, p):
    xs = sorted(xs)
    return round(xs[min(len(xs) - 1, int(round(p * (len(xs) - 1))))], 3)

trace = []
groups = {}
cases = [
    ('empty_expression', 'JSON.stringify({ok:true,n:6*7})'),
    ('minimal_ts_probe', 'var r={n:6*7,tag:"pilot"}; JSON.stringify(r)'),
    ('full_bundle_readonly', wrapper({'protocolVersion': 1, 'requestId': 'bench-fixed', 'op': 'probe', 'args': {'value': 42}, 'bundleId': bid})),
]
for name, expr in cases:
    lats, errs = [], 0
    for _ in range(100):
        code, out, err, dt = run(expr + '\n')
        lats.append(dt)
        ok = code == 0 and (('"n":42' in out) if name != 'full_bundle_readonly' else (json.loads(out).get('ok') and json.loads(out)['data']['n'] == 42))
        if not ok:
            errs += 1
        trace.append({'group': name, 'exit': code, 'ms': dt})
    groups[name] = {'bytes': len((expr + '\n').encode()), 'count': 100, 'errors': errs, 'p50_ms': pct(lats, .5), 'p95_ms': pct(lats, .95), 'min_ms': min(lats), 'max_ms': max(lats)}

ok30 = 0
for _ in range(30):
    rid = 'p0-' + uuid.uuid4().hex[:16]
    code, out, _, _ = run(wrapper({'protocolVersion': 1, 'requestId': rid, 'op': 'probe', 'args': {'value': 42}, 'bundleId': bid}) + '\n')
    try:
        r = json.loads(out.strip())
    except Exception:
        r = {}
    if code == 0 and r.get('ok') and r.get('requestId') == rid and r.get('data', {}).get('n') == 42 and r.get('bundleId') == bid:
        ok30 += 1

samples = ['中文"\\换行\n\u2028\u2029', '"); globalThis.__pilotPwned=1; //', '\\u2028 literal']
t02 = []
for s in samples:
    code, out, _, _ = run(wrapper({'protocolVersion': 1, 'requestId': 't02-' + uuid.uuid4().hex[:8], 'op': 'probe', 'args': {'echo': s}, 'bundleId': bid}) + '\n')
    t02.append(code == 0 and json.loads(out)['data']['echo'] == s)
marker = run('JSON.stringify(typeof globalThis.__pilotPwned)\n')[1].strip()

neg_exit, neg_out, _, _ = run('throw new Error("boom-probe")\n')
neg_op = run(wrapper({'protocolVersion': 1, 'requestId': 'neg1', 'op': 'nope', 'args': {}, 'bundleId': bid}) + '\n')[1]
neg_ver = run(wrapper({'protocolVersion': 2, 'requestId': 'neg2', 'op': 'probe', 'args': {}, 'bundleId': bid}) + '\n')[1]

# App quit / IPC offline must fail bounded; reopen must recover without touching init.js.
subprocess.run(['osascript', '-e', 'tell application "Hammerspoon 2" to quit'], capture_output=True, timeout=10)
for _ in range(40):
    if subprocess.run(['pgrep', '-x', 'Hammerspoon 2'], capture_output=True).returncode != 0:
        break
    time.sleep(0.2)
code_off, out_off, err_off, dt_off = run('JSON.stringify({n:6*7})\n', timeout=4)
subprocess.run(['open', '-a', 'Hammerspoon 2'], check=True)
reopened = False
for i in range(60):
    time.sleep(0.25)
    c, o, _, _ = run('JSON.stringify({n:6*7,ipc:hs.ipc.isListening})\n', timeout=3)
    if c == 0 and '"ipc":true' in o:
        reopened = True
        break

# Reload while app running -> bridge still works and leaves no globals.
run('hs.reload(); "reload"\n')
time.sleep(2.5)
after_reload = False
for _ in range(20):
    c, o, _, _ = run(wrapper({'protocolVersion': 1, 'requestId': 'rl-' + uuid.uuid4().hex[:6], 'op': 'probe', 'args': {}, 'bundleId': bid}) + '\n')
    if c == 0 and json.loads(o).get('ok'):
        after_reload = True
        break
leftover = run('JSON.stringify(Object.getOwnPropertyNames(globalThis).filter(function(k){return k.indexOf("__hs2Pilot")===0}))\n')[1].strip()

res = {
    'groups': groups, 'consecutive42': ok30, 't02Roundtrip': all(t02), 'injectionMarkerType': marker,
    'exceptionsExitCode': neg_exit, 'unknownOpRejected': '"ok":false' in neg_op and 'UNKNOWN_OP' in neg_op,
    'versionMismatchRejected': '"ok":false' in neg_ver and 'VERSION_MISMATCH' in neg_ver,
    'appOfflineProbe': {'exit': code_off, 'ms': dt_off, 'nonZero': code_off != 0},
    'reopenedIPC': reopened, 'afterReloadOK': after_reload, 'leftoverGlobals': leftover,
}
res['pass'] = all([
    all(g['errors'] == 0 for g in groups.values()), ok30 == 30, all(t02), marker == '"undefined"',
    neg_exit != 0, res['unknownOpRejected'], res['versionMismatchRejected'], code_off != 0 and dt_off < 4000,
    reopened, after_reload, leftover == '[]',
])
json.dump(res, open(os.path.join(OUT, 'results.json'), 'w'), indent=2)
env = {'sw_vers': subprocess.check_output(['sw_vers'], text=True).strip(), 'arch': platform.machine(), 'hs2': subprocess.check_output([hs2, '--version'], text=True).strip(), 'bundleId': bid, 'date': datetime.datetime.now().isoformat()}
json.dump(env, open(os.path.join(OUT, 'environment.json'), 'w'), indent=2)
with open(os.path.join(OUT, 'trace.jsonl'), 'w') as f:
    for t in trace:
        f.write(json.dumps(t) + '\n')
print(json.dumps(res, indent=2))
sys.exit(0 if res['pass'] else 1)
