declare const __HS2PILOT_BUILD_ID__: string;

export const BUILD_ID = typeof __HS2PILOT_BUILD_ID__ === 'string' ? __HS2PILOT_BUILD_ID__ : 'unversioned';

export function start(opts: { buildId?: string } = {}): { buildId: string; listeners: number } {
  const g = globalThis as unknown as Record<string, unknown>;
  const buildId = opts.buildId || BUILD_ID;
  if (buildId.indexOf('runtime-fail') !== -1) {
    throw new Error('injected business runtime failure: ' + buildId);
  }
  if (buildId.indexOf('ipc-stop') !== -1) {
    hs.ipc.stop();
  }
  let count = 0;
  const record = (source: string) => {
    count += 1;
    const fn = g.__hs2PilotDevEvent as ((stage: string, message: string, data?: unknown) => void) | undefined;
    if (fn) fn('event', 'test hotkey triggered via ' + source, { count: count });
  };
  const hk = hs.hotkey.bind(['ctrl', 'alt', 'shift'], 'p', function () { record('hotkey'); });
  g.__hs2PilotTestTrigger = function () { record('direct'); return count; };
  const onEvent = g.__hs2PilotDevEvent as ((stage: string, message: string, data?: unknown) => void) | undefined;
  if (onEvent) onEvent('loaded', 'business bundle initialized', { buildId: buildId, count: count });
  return { buildId: buildId, listeners: hk ? 1 : 0 };
}
