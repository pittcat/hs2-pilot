import { PilotError, PROTOCOL_VERSION, ProtocolRequest, Rect } from './types';

const REQUEST_ID_RE = /^[A-Za-z0-9._-]{1,80}$/;
const TOP_KEYS = ['protocolVersion', 'requestId', 'op', 'args', 'bundleId'];
const PTY_RE = /^\/dev\/(ttys[0-9]{3,4}|pts\/[0-9]{1,6})$/;

const OPS: Record<string, string[]> = {
  probe: ['value', 'echo'],
  health: [],
  'window.list': ['pid', 'includeTitle'],
  'window.focused': ['includeTitle'],
  'screen.list': [],
  'windows.inspect': ['ids'],
  'window.focus': ['id', 'pid'],
  'windows.applyFrames': ['moves', 'skipMatching', 'tolerance', 'focusId'],
  'geometry.splitRects': ['x', 'y', 'w', 'h', 'ratio'],
  'preview.bridge': ['action', 'uri', 'source'],
  'notify.enqueue': ['item', 'url', 'token'],
  'config.reload': [],
  'dev.status': [],
  'dev.scenario': ['action', 'params'],
};

export function checkKeys(obj: Record<string, unknown>, allowed: string[], code: string): void {
  for (const k of Object.keys(obj)) {
    if (allowed.indexOf(k) === -1) {
      throw new PilotError(code, 'unknown field: ' + k);
    }
  }
}

function isPlainObject(v: unknown): v is Record<string, unknown> {
  return typeof v === 'object' && v !== null && !Array.isArray(v);
}

export function requireInt(v: unknown, name: string, min: number, max: number): number {
  if (typeof v !== 'number' || !Number.isFinite(v) || Math.floor(v) !== v || v < min || v > max) {
    throw new PilotError('INVALID_ARGUMENT', name + ' must be an integer in [' + min + ',' + max + ']');
  }
  return v;
}

export function requireFinite(v: unknown, name: string): number {
  if (typeof v !== 'number' || !Number.isFinite(v)) {
    throw new PilotError('INVALID_ARGUMENT', name + ' must be a finite number');
  }
  return v;
}

export function requireBool(v: unknown, name: string): boolean {
  if (typeof v !== 'boolean') {
    throw new PilotError('INVALID_ARGUMENT', name + ' must be boolean');
  }
  return v;
}

export function readRect(v: unknown, name: string): Rect {
  if (!isPlainObject(v)) throw new PilotError('INVALID_ARGUMENT', name + ' must be a rect');
  checkKeys(v, ['x', 'y', 'w', 'h'], 'INVALID_ARGUMENT');
  const r = { x: requireFinite(v.x, 'x'), y: requireFinite(v.y, 'y'), w: requireFinite(v.w, 'w'), h: requireFinite(v.h, 'h') };
  if (r.w <= 0 || r.h <= 0 || r.w > 100000 || r.h > 100000) {
    throw new PilotError('INVALID_ARGUMENT', name + ' dimensions out of range');
  }
  return r;
}

export function parseAndValidate(raw: unknown): ProtocolRequest {
  if (typeof raw === 'string') {
    try {
      raw = JSON.parse(raw);
    } catch (_) {
      throw new PilotError('INVALID_REQUEST', 'request is not valid JSON');
    }
  }
  if (!isPlainObject(raw)) throw new PilotError('INVALID_REQUEST', 'request must be an object');
  checkKeys(raw, TOP_KEYS, 'INVALID_REQUEST');
  if (raw.protocolVersion !== PROTOCOL_VERSION) {
    throw new PilotError('VERSION_MISMATCH', 'unsupported protocolVersion');
  }
  if (typeof raw.requestId !== 'string' || !REQUEST_ID_RE.test(raw.requestId)) {
    throw new PilotError('INVALID_REQUEST', 'invalid requestId');
  }
  if (typeof raw.op !== 'string' || !Object.prototype.hasOwnProperty.call(OPS, raw.op)) {
    throw new PilotError('UNKNOWN_OP', 'unsupported operation');
  }
  if (!isPlainObject(raw.args)) throw new PilotError('INVALID_REQUEST', 'args must be an object');
  checkKeys(raw.args, OPS[raw.op], 'INVALID_ARGUMENT');
  if (raw.bundleId !== undefined && (typeof raw.bundleId !== 'string' || raw.bundleId.length > 128)) {
    throw new PilotError('INVALID_REQUEST', 'invalid bundleId');
  }
  validateArgs(raw.op, raw.args);
  return { protocolVersion: PROTOCOL_VERSION, requestId: raw.requestId, op: raw.op, args: raw.args, bundleId: raw.bundleId as string | undefined };
}

export function validateArgs(op: string, args: Record<string, unknown>): void {
  switch (op) {
    case 'probe':
      if ('value' in args && (typeof args.value !== 'number' || !Number.isFinite(args.value))) {
        throw new PilotError('INVALID_ARGUMENT', 'value must be finite');
      }
      if ('echo' in args && (typeof args.echo !== 'string' || args.echo.length > 4096)) {
        throw new PilotError('INVALID_ARGUMENT', 'echo must be a string up to 4096 chars');
      }
      break;
    case 'window.list':
    case 'window.focused':
      if ('pid' in args && op === 'window.list') requireInt(args.pid, 'pid', 1, 10000000);
      if ('includeTitle' in args) requireBool(args.includeTitle, 'includeTitle');
      break;
    case 'windows.inspect': {
      if (!Array.isArray(args.ids) || args.ids.length < 1 || args.ids.length > 16) {
        throw new PilotError('INVALID_ARGUMENT', 'ids must contain 1..16 items');
      }
      for (const id of args.ids) requireInt(id, 'id', 1, 2147483647);
      break;
    }
    case 'window.focus':
      requireInt(args.id, 'id', 1, 2147483647);
      if ('pid' in args) requireInt(args.pid, 'pid', 1, 10000000);
      break;
    case 'windows.applyFrames': {
      if (!Array.isArray(args.moves) || args.moves.length < 1 || args.moves.length > 4) {
        throw new PilotError('INVALID_ARGUMENT', 'moves must contain 1..4 items');
      }
      for (const m of args.moves) {
        if (!isPlainObject(m)) throw new PilotError('INVALID_ARGUMENT', 'move must be object');
        checkKeys(m, ['id', 'pid', 'target', 'expected', 'screenUuid'], 'INVALID_ARGUMENT');
        requireInt(m.id, 'id', 1, 2147483647);
        if ('pid' in m) requireInt(m.pid, 'pid', 1, 10000000);
        readRect(m.target, 'target');
        if ('expected' in m && m.expected !== undefined) readRect(m.expected, 'expected');
        if ('screenUuid' in m && (typeof m.screenUuid !== 'string' || m.screenUuid.length > 128)) {
          throw new PilotError('INVALID_ARGUMENT', 'screenUuid invalid');
        }
      }
      if ('skipMatching' in args) requireBool(args.skipMatching, 'skipMatching');
      if ('tolerance' in args) {
        const t = requireFinite(args.tolerance, 'tolerance');
        if (t < 0 || t > 20) throw new PilotError('INVALID_ARGUMENT', 'tolerance out of range');
      }
      if ('focusId' in args && args.focusId !== undefined) requireInt(args.focusId, 'focusId', 1, 2147483647);
      break;
    }
    case 'geometry.splitRects': {
      readRect({ x: args.x, y: args.y, w: args.w, h: args.h }, 'frame');
      const ratio = requireFinite(args.ratio, 'ratio');
      if (ratio < 0.3 || ratio > 0.7) throw new PilotError('INVALID_ARGUMENT', 'ratio must be in [0.3,0.7]');
      break;
    }
    case 'preview.bridge':
      if (args.action !== 'status' && args.action !== 'open' && args.action !== 'exit') {
        throw new PilotError('INVALID_ARGUMENT', 'invalid preview action');
      }
      if (args.action === 'open') {
        if (typeof args.uri !== 'string' || !args.uri.startsWith('file://') || args.uri.length > 4096 || /[\x00-\x1f\x7f#?]/.test(args.uri)) {
          throw new PilotError('INVALID_ARGUMENT', 'preview uri must be a plain local file:// URI');
        }
        const src = args.source;
        if (!isPlainObject(src) || Object.keys(src).length !== 1 || typeof src.tty !== 'string' || !PTY_RE.test(src.tty)) {
          throw new PilotError('INVALID_ARGUMENT', 'preview source must contain only a local PTY tty');
        }
      } else {
        if ('uri' in args) throw new PilotError('INVALID_ARGUMENT', 'uri is only allowed for preview open');
        if ('source' in args) throw new PilotError('INVALID_ARGUMENT', 'source is only allowed for preview open');
      }
      break;
    case 'dev.scenario': {
      const act = args.action;
      if (act !== 'discover' && act !== 'preflight' && act !== 'arrange' && act !== 'act' && act !== 'restore') {
        throw new PilotError('INVALID_ARGUMENT', 'invalid dev.scenario action');
      }
      const hasP = 'params' in args;
      if (act === 'act' && !hasP) throw new PilotError('INVALID_ARGUMENT', 'params required for dev.scenario act');
      if (hasP) {
        if (!isPlainObject(args.params)) throw new PilotError('INVALID_ARGUMENT', 'dev.scenario params must be object');
        const pm = args.params;
        if (Object.keys(pm).length > 8) throw new PilotError('INVALID_ARGUMENT', 'dev.scenario params too large');
        checkKeys(pm, ['scenario', 'runToken', 'subAction', 'windowId'], 'INVALID_ARGUMENT');
        for (const k of ['scenario', 'runToken']) {
          if (k in pm && (typeof pm[k] !== 'string' || (pm[k] as string).length === 0 || (pm[k] as string).length > 80)) {
            throw new PilotError('INVALID_ARGUMENT', 'invalid dev.scenario ' + k);
          }
        }
        if ('subAction' in pm) {
          const sub = pm.subAction;
          if (sub !== 'hotkey-direct' && sub !== 'hotkey-physical' && sub !== 'close-test-window' && sub !== 'noop') {
            throw new PilotError('INVALID_ARGUMENT', 'unsupported dev.scenario subAction');
          }
        }
        if ('windowId' in pm) requireInt(pm.windowId, 'windowId', 1, 2147483647);
        if (act === 'act' && !('subAction' in pm)) throw new PilotError('INVALID_ARGUMENT', 'subAction required for dev.scenario act');
        if (pm.subAction === 'close-test-window' && !('windowId' in pm)) {
          throw new PilotError('INVALID_ARGUMENT', 'windowId required for close-test-window');
        }
      }
      break;
    }
    case 'notify.enqueue':
      if (!isPlainObject(args.item) || typeof args.url !== 'string' || typeof args.token !== 'string') {
        throw new PilotError('INVALID_ARGUMENT', 'invalid notify arguments');
      }
      break;
  }
}
