import { PilotError, PROTOCOL_VERSION, ProtocolResponse } from './types';
import { parseAndValidate } from './protocol';
import { applyFrames, devScenario, focusWindow, focusedWindow, healthData, inspectWindows, listScreens, listWindows, previewBridge, splitRects, windowJSON } from './windows';

function dispatch(op: string, args: Record<string, unknown>): unknown {
  switch (op) {
    case 'probe':
      return { n: 6 * 7, value: args.value === undefined ? 42 : args.value, echo: args.echo === undefined ? null : args.echo, runtime: 'hs2-typescript' };
    case 'health':
      return healthData();
    case 'window.list':
      return listWindows(args);
    case 'window.focused': {
      const w = focusedWindow(args);
      return { focused: w !== null, window: w };
    }
    case 'screen.list':
      return listScreens();
    case 'windows.inspect':
      return inspectWindows(args.ids as number[]);
    case 'window.focus':
      return focusWindow(args);
    case 'windows.applyFrames':
      return applyFrames(args);
    case 'geometry.splitRects':
      return splitRects(args);
    case 'preview.bridge':
      return previewBridge(args);
    case 'config.reload':
      hs.timer.doAfter(0.1, function () { hs.reload(); });
      return { scheduled: true };
    case 'dev.status': {
      const st = (globalThis as unknown as Record<string, unknown>).__hs2PilotDev || null;
      return { status: st };
    }
    case 'dev.scenario':
      return devScenario(args);
    case 'notify.enqueue': {
      const mod = (globalThis as unknown as Record<string, unknown>).__hs2PilotNotify as { enqueue?: (x: unknown) => unknown } | undefined;
      if (!mod || typeof mod.enqueue !== 'function') throw new PilotError('NOTIFY_MODULE_NOT_LOADED', 'resident notify module is not loaded');
      return mod.enqueue({ item: args.item, url: args.url, token: args.token });
    }
  }
  throw new PilotError('UNKNOWN_OP', 'unsupported operation');
}

export function run(rawRequest: unknown, bundleId: string): string {
  let requestId = '';
  try {
    if (rawRequest && typeof rawRequest === 'object' && typeof (rawRequest as { requestId?: unknown }).requestId === 'string') {
      requestId = (rawRequest as { requestId: string }).requestId;
    }
    const req = parseAndValidate(rawRequest);
    requestId = req.requestId;
    if (req.bundleId && req.bundleId !== bundleId) {
      throw new PilotError('BUNDLE_MISMATCH', 'request bundleId does not match runtime bundle');
    }
    const data = dispatch(req.op, req.args);
    const resp: ProtocolResponse = { protocolVersion: PROTOCOL_VERSION, requestId: requestId, bundleId: bundleId, ok: true, data: data };
    return JSON.stringify(resp);
  } catch (err) {
    const pe = err instanceof PilotError ? err : null;
    const message = pe ? pe.message : (err instanceof Error ? String(err.message || err) : 'runtime exception');
    const resp: ProtocolResponse = {
      protocolVersion: PROTOCOL_VERSION,
      requestId: requestId,
      bundleId: bundleId,
      ok: false,
      error: { code: pe ? pe.code : 'RUNTIME_ERROR', message: message, recovery: pe && pe.recovery ? pe.recovery : undefined },
    };
    return JSON.stringify(resp);
  }
}
