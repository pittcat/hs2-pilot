declare const __HS2PILOT_BUILD_ID__: string;

interface DevAPI {
  registerResource(kind: string, id: string, description: string, handle: unknown): unknown;
  markTriggered(id: string, data?: Record<string, unknown>): boolean;
  wrapCallback(resourceId: string, fn: (...args: any[]) => any): (...args: any[]) => any;
  stopResources(): boolean;
}

function devAPI(): DevAPI {
  return (globalThis as unknown as Record<string, unknown>).__hs2PilotDevAPI as DevAPI;
}

export const BUILD_ID = typeof __HS2PILOT_BUILD_ID__ === 'string' ? __HS2PILOT_BUILD_ID__ : 'unversioned';

export function start(opts: { buildId?: string; intervalSeconds?: number } = {}): { buildId: string; listeners: number } {
  const api = devAPI();
  const seconds = opts.intervalSeconds && opts.intervalSeconds >= 0.5 ? opts.intervalSeconds : 1;
  const tick = api.wrapCallback('heartbeat-timer', function () {
    api.markTriggered('heartbeat-timer', { source: 'timer' });
  });
  const timer = hs.timer.doEvery(seconds, tick);
  if (!timer) throw new Error('failed to start timer for heartbeat template');
  api.registerResource('timer', 'heartbeat-timer', 'repeating timer heartbeat', timer);
  return { buildId: opts.buildId || BUILD_ID, listeners: 1 };
}

export function stop(): void {
  devAPI().stopResources();
}
