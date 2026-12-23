#!/usr/bin/env bash
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
OUT="${1:-$ROOT/artifacts/memory-$(date +%Y%m%d-%H%M%S)}"
mkdir -p "$OUT"
PID="$(pgrep -x hs2-pilot | head -1)"
if [[ -z "${PID:-}" ]]; then
  echo "hs2-pilot daemon is not running" >&2
  exit 1
fi
CFG="${HS2_PILOT_CONFIG_DIR:-$HOME/Library/Application Support/hs2-pilot}"
TF="$CFG/credentials/inspect.token"
./build/memrunner \
  -pid "$PID" \
  -token-file "$TF" \
  -idle-sec "${IDLE_SEC:-300}" \
  -share-sec "${SHARE_SEC:-60}" \
  -round-idle-sec "${ROUND_IDLE_SEC:-20}" \
  -out "$OUT/memory.json" > "$OUT/stdout.log"
python3 - "$OUT" <<'PY'
import json, os, platform, subprocess, sys
out = sys.argv[1]
m = json.load(open(os.path.join(out, 'memory.json')))
env = {
    'sw_vers': subprocess.check_output(['sw_vers'], text=True).strip(),
    'arch': platform.machine(),
    'go': subprocess.check_output(['go', 'version'], text=True).strip(),
    'tool': 'memrunner sampling /bin/ps RSS every 1s; service-only RSS (excludes MCP client and hs2 child processes)',
}
json.dump(env, open(os.path.join(out, 'environment.json'), 'w'), indent=2)
idle = m['idle']
last = m['sustainedRounds'][-1]
res = {
    'idleWithin30MiB': idle['targetLe30MiB'],
    'sharedWithin10MiBDelta': all(x['deltaTargetLe10MiB'] for x in m['shared']),
    'finalRoundRSSDriftWithin10MiB': last['deltaVsInitialIdleMiB'] <= 10.0,
    'zeroQueryErrors': all(r['errors'] == 0 for r in m['sustainedRounds']),
    'hs2ConcurrencyAtMost1': all(r['hs2ChildPeakConcurrent'] <= 1 for r in m['sustainedRounds']) and idle['hs2ChildrenPeakDuringIdle'] == 0,
    'singleDaemonProcess': all(x['serviceProcCount'] == 1 for x in m['shared']) and idle['serviceProcCount'] == 1,
    'noUnexpectedRestartOrInvalidSample': m.get('unexpectedRestarts', 1) == 0 and m.get('valid') is True and all(r['postRoundIdleMedianMiB'] > 0 for r in m['sustainedRounds']),
}
res['pass'] = all(res.values())
json.dump(res, open(os.path.join(out, 'summary.json'), 'w'), indent=2)
print(json.dumps(res, indent=2))
sys.exit(0 if res['pass'] else 1)
PY
