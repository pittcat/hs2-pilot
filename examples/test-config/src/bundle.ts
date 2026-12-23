import { sdk } from './sdk';
import { SCENARIO_CATALOG } from './scenarios';

declare const __HS2PILOT_BUILD_ID__: string;

export { SCENARIO_CATALOG } from './scenarios';
export const BUILD_ID = typeof __HS2PILOT_BUILD_ID__ === 'string' ? __HS2PILOT_BUILD_ID__ : 'unversioned';

let activeDirectTrigger: (() => number) | null = null;

export function testTrigger(): number {
  if (!activeDirectTrigger) throw new Error('test hotkey trigger is not initialized');
  return activeDirectTrigger();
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
  let count = 0;
  const runAction = (source: string): void => {
    count += 1;
    sdk.markTriggered('test-hotkey', { source: source, count: count });
    const cb = g.__hs2PilotDevEvent as ((stage: string, message: string, data?: unknown) => void) | undefined;
    if (cb) cb('event', 'test hotkey triggered via ' + source, { count: count, source: source });
    if (mode === 'callback-fail') {
      throw new Error('injected callback exception for resource test-hotkey');
    }
  };
  const physicalHandler = sdk.wrap('test-hotkey', function (): void { runAction('physical'); });
  const directHandler = sdk.wrap('test-hotkey', function (): void { runAction('direct'); });
  const hk = hs.hotkey.bind(['ctrl', 'alt', 'shift'], 'p', physicalHandler);
  sdk.register('hotkey', 'test-hotkey', 'ctrl-alt-shift-p', hk);
  activeDirectTrigger = function () { directHandler(); return count; };
  g.__hs2PilotTestTrigger = activeDirectTrigger;
  sdk.emit('loaded', 'bundle-initialized', { buildId: buildId, mode: mode });
  if (mode === 'init-partial-fail') {
    throw new Error('injected failure after partial resource registration');
  }
  sdk.emit('business', 'loaded-summary', { buildId: buildId });
  return { buildId: buildId, listeners: hk ? 1 : 0 };
}

export function start(opts: { buildId?: string } = {}): { buildId: string; listeners: number } {
  return startWith('', opts);
}
