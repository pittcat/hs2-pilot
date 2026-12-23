#!/usr/bin/env python3
import json, os, subprocess, sys, time, urllib.request, urllib.error

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
BIN = os.path.join(ROOT, 'hs2-pilot')
CRED = os.path.join(os.path.expanduser('~'), 'Library', 'Application Support', 'hs2-pilot', 'credentials')
OUT = sys.argv[1] if len(sys.argv) > 1 else os.path.join(ROOT, 'artifacts/p1-e2e')
os.makedirs(OUT, exist_ok=True)
helper = subprocess.Popen([os.path.join(ROOT, 'build/testwindows')], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
trace = []
res = {}

def run(args):
    p = subprocess.run([BIN] + args, capture_output=True, text=True, timeout=20)
    trace.append({'args': args, 'exit': p.returncode})
    try:
        d = json.loads(p.stdout)
    except Exception:
        d = None
    return p.returncode, d

try:
    time.sleep(1.8)
    lt = os.path.join(CRED, 'layout.token')
    it = os.path.join(CRED, 'inspect.token')
    _, wl = run(['window', 'list', '--include-title', '--token-file', os.path.join(CRED, 'titles.token'), '--json'])
    twins = [w for w in wl['windows'] if w.get('title') == 'PILOT-SAME-NAME']
    res['sameNameWindows'] = {'count': len(twins), 'distinct': len({w['id'] for w in twins})}
    focus_ok = True
    for w in twins:
        subprocess.run(['hs2', '--no-prompt'], input=f'hs.window.forID({w["id"]}).focus()\n', text=True, capture_output=True)
        time.sleep(0.7)
        _, f = run(['window', 'focused', '--token-file', lt, '--json'])
        focus_ok = focus_ok and (f.get('window') or {}).get('id') == w['id']
    res['focusRoundtripOK'] = focus_ok and len(twins) == 2
    _, f_ins = run(['window', 'focused', '--json'])
    res['inspectNoTitle'] = 'title' not in ((f_ins.get('window') or {}))

    p = subprocess.run([os.path.join(ROOT, 'build/e2ehelper'), '-mode', 'mcpcheck', '-clients', '2', '-calls', '100', '-concurrency', '2', '-token-file', it], capture_output=True, text=True, timeout=90)
    res['mcp100AndTwoClients'] = json.loads(p.stdout)
    before = run(['window', 'list', '--token-file', lt, '--json'])[1]['windows']
    p = subprocess.run([os.path.join(ROOT, 'build/e2ehelper'), '-mode', 'call', '-tool', 'hs2_layout_split', '-token-file', it, '-args', '{"leftId":1,"rightId":2,"snapshotId":"snp_1234567890ab"}'], capture_output=True, text=True)
    h = json.loads(p.stdout)
    after = run(['window', 'list', '--token-file', lt, '--json'])[1]['windows']
    res['hiddenToolRejected'] = ('hs2_layout_split' not in h['tools']) and h['isError'] and before == after

    cfg_layout_off = True
    # Direct write via layout token fails when layout disabled only if disabled; also test inspect titles forbidden.
    p_t, d_t = run(['window', 'list', '--include-title', '--json'])
    p_tl, d_tl = run(['window', 'list', '--include-title', '--token-file', lt, '--json'])
    res['titlesForbiddenOnInspect'] = d_t and d_t.get('code') == 'FORBIDDEN' and p_t == 1 and d_tl.get('code') == 'FORBIDDEN' and p_tl == 1

    def raw(tok=None, host=None, origin=None):
        body = json.dumps({'jsonrpc': '2.0', 'id': 1, 'method': 'initialize', 'params': {'protocolVersion': '2025-06-18', 'capabilities': {}, 'clientInfo': {'name': 't', 'version': '1'}}}).encode()
        r = urllib.request.Request('http://127.0.0.1:17321/mcp', data=body, method='POST')
        r.add_header('Content-Type', 'application/json')
        r.add_header('Accept', 'application/json, text/event-stream')
        if tok: r.add_header('Authorization', 'Bearer ' + tok)
        if host: r.add_header('Host', host)
        if origin: r.add_header('Origin', origin)
        try:
            with urllib.request.urlopen(r, timeout=5) as resp: return resp.status
        except urllib.error.HTTPError as e: return e.code
    itok = open(it).read().strip()
    res['httpSecurity'] = {'none': raw(), 'bad': raw('f' * 64), 'host': raw(itok, host='evil.example'), 'origin': raw(itok, origin='https://evil.example')}
    res['doctorOK'] = run(['doctor', '--json'])[1]['ok']
    res['pass'] = all([
        res['sameNameWindows']['count'] == 2 and res['sameNameWindows']['distinct'] == 2, res['focusRoundtripOK'], res['inspectNoTitle'],
        res['mcp100AndTwoClients']['errors'] == 0 and res['mcp100AndTwoClients']['concurrentErrors'] == 0, res['hiddenToolRejected'],
        res['titlesForbiddenOnInspect'], res['httpSecurity'] == {'none': 401, 'bad': 401, 'host': 403, 'origin': 403}, res['doctorOK'],
    ])
finally:
    helper.terminate()
    helper.wait(timeout=5)

json.dump(res, open(os.path.join(OUT, 'results.json'), 'w'), indent=2)
json.dump({'date': time.strftime('%Y-%m-%dT%H:%M:%S'), 'client': 'modelcontextprotocol/go-sdk v1.9.1'}, open(os.path.join(OUT, 'environment.json'), 'w'), indent=2)
with open(os.path.join(OUT, 'trace.jsonl'), 'w') as f:
    for t in trace:
        f.write(json.dumps(t) + '\n')
print(json.dumps(res, indent=2))
sys.exit(0 if res.get('pass') else 1)
