export interface ScenarioCatalogEntry {
  name: string;
  description: string;
  layer: string;
  requiredScopes: string[];
  allowedActions: string[];
  triggerCapability: string;
}

export const SCENARIO_CATALOG: ScenarioCatalogEntry[] = [
  { name: 'build-error-no-deploy', description: 'TS build failure leaves candidate and running bundle unchanged', layer: 'integration', requiredScopes: ['dev'], allowedActions: ['build'], triggerCapability: 'build' },
  { name: 'init-error-recovery', description: 'Init exception rolls back and verifies previous version', layer: 'integration', requiredScopes: ['dev'], allowedActions: ['build', 'reload'], triggerCapability: 'reload' },
  { name: 'hotkey-single-fire', description: 'One hotkey trigger produces exactly one semantic event with matching source', layer: 'integration', requiredScopes: ['dev'], allowedActions: ['hotkey-direct', 'hotkey-physical'], triggerCapability: 'hotkey' },
  { name: 'reload-no-duplicate-resources', description: 'Repeated reloads keep controlled hotkey count constant and single fire', layer: 'integration', requiredScopes: ['dev'], allowedActions: ['build', 'reload', 'hotkey-direct'], triggerCapability: 'hotkey+inventory' },
  { name: 'app-focus', description: 'Focus an owned test window and read back focusedWindow by ID, then restore focus', layer: 'integration', requiredScopes: ['dev', 'inspect'], allowedActions: ['focus'], triggerCapability: 'window-focus' },
  { name: 'window-split', description: 'Split two owned test windows and read back frames/screen, then restore frames', layer: 'integration', requiredScopes: ['dev', 'layout'], allowedActions: ['applyFrames'], triggerCapability: 'window-split' },
  { name: 'layout-restore', description: 'Save and restore two owned test windows geometry and focus with tolerance', layer: 'integration', requiredScopes: ['dev', 'layout'], allowedActions: ['applyFrames'], triggerCapability: 'window-split+restore' },
  { name: 'target-window-closed', description: 'Close an owned test window and verify target disappearance without affecting other windows', layer: 'integration', requiredScopes: ['dev'], allowedActions: ['close-test-window'], triggerCapability: 'window-close' },
  { name: 'version-rollback', description: 'Roll back between verified versions and read back buildId/runtimeId/window query', layer: 'integration', requiredScopes: ['dev'], allowedActions: ['build', 'reload', 'rollback'], triggerCapability: 'version-store' },
  { name: 'unknown-write-readback', description: 'Unknown write outcome performs readback without blind write replay', layer: 'integration', requiredScopes: ['dev'], allowedActions: ['focus'], triggerCapability: 'readback' },
];

export const SCENARIO_NAMES: string[] = SCENARIO_CATALOG.map((s) => s.name);
