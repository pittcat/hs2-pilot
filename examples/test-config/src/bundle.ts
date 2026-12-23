declare const __HS2PILOT_BUILD_ID__: string;

export const BUILD_ID = typeof __HS2PILOT_BUILD_ID__ === 'string' ? __HS2PILOT_BUILD_ID__ : 'unversioned';

interface DevAPI {
  log(level: string, stage: string, message: string, data?: unknown, stack?: string[] | null, extra?: Record<string, unknown>): unknown;
  wrapCallback(resourceId: string, fn: (...args: unknown[]) => unknown): (...args: unknown[]) => unknown;
}

export function startWith(mode: string, opts: { buildId?: string } = {}): { buildId: string; listeners: number } {
  const g = globalThis as unknown as Record<string, unknown>;
  const buildId = opts.buildId || BUILD_ID;
  if (mode === 'runtime-fail' || buildId.indexOf('runtime-fail') !== -1) {
    throw new Error('injected business runtime failure: ' + mode);
  }
  if (mode === 'ipc-stop' || buildId.indexOf('ipc-stop') !== -1) {
    hs.ipc.stop();
  }
  const devAPI = g.__hs2PilotDevAPI as DevAPI | undefined;
  let count = 0;
  const handler = function (): void {
    count += 1;
    const cb = g.__hs2PilotDevEvent as ((stage: string, message: string, data?: unknown) => void) | undefined;
    if (cb) cb('event', 'test hotkey triggered via direct/hotkey callback', { count: count, source: 'callback' });
    if (mode === 'callback-fail') {
      throw new Error('injected callback exception for resource test-hotkey');
    }
  };
  const wrapped = devAPI && typeof devAPI.wrapCallback === 'function' ? devAPI.wrapCallback('test-hotkey', handler) : handler;
  const hk = hs.hotkey.bind(['ctrl', 'alt', 'shift'], 'p', wrapped);
  g.__hs2PilotTestTrigger = function () { (wrapped as () => void)(); return count; };
  if (devAPI) {
    devAPI.log('info', 'loaded', 'business bundle initialized', { buildId: buildId, mode: mode });
  } else {
    const onEvent = g.__hs2PilotDevEvent as ((stage: string, message: string, data?: unknown) => void) | undefined;
    if (onEvent) onEvent('loaded', 'business bundle initialized', { buildId: buildId });
  }
  return { buildId: buildId, listeners: hk ? 1 : 0 };
}

export function start(opts: { buildId?: string } = {}): { buildId: string; listeners: number } {
  return startWith('', opts);
}
