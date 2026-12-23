package devcfg

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"hs2-pilot/internal/config"
	"hs2-pilot/internal/protocol"
)

// Setup writes an isolated init.js bootstrap that starts IPC before loading bundle.js.
func Setup(testDir, bundleAbsPath string) (string, error) {
	if !filepath.IsAbs(testDir) || filepath.Clean(testDir) == "/" {
		return "", protocol.E("INVALID_ARGUMENT", "testDir must be an absolute path", "")
	}
	home, _ := os.UserHomeDir()
	for _, d := range []string{filepath.Join(home, ".config", "Hammerspoon2"), filepath.Join(home, ".hammerspoon")} {
		if filepath.Clean(testDir) == d {
			return "", protocol.E("INVALID_ARGUMENT", "refusing to overwrite daily Hammerspoon config directory", "")
		}
	}
	if err := config.EnsurePrivateDir(testDir); err != nil {
		return "", err
	}
	bLit, _ := json.Marshal(bundleAbsPath)
	js := fmt.Sprintf(`// hs2-pilot isolated test bootstrap v1 — generated; IPC starts first.
hs.ipc.start()
;(function () {
  var runtimeId = 'rt-' + Date.now().toString(36) + '-' + Math.floor(Math.random() * 1e9).toString(36)
  var events = []
  function push(stage, message, data) {
    events.push({ ts: Date.now(), stage: String(stage), message: String(message || '').slice(0, 300), data: data || null })
    if (events.length > 50) events.shift()
  }
  var state = { runtimeId: runtimeId, buildId: null, ready: false, listeners: 0, stage: 'boot', ts: Date.now(), events: events }
  globalThis.__hs2PilotDev = state
  globalThis.__hs2PilotDevEvent = function (stage, message, data) { state.ts = Date.now(); push(stage, message, data) }
  globalThis.__hs2PilotDevReady = function (buildId, listeners) {
    state.buildId = String(buildId); state.listeners = Number(listeners || 0)
    state.ready = true; state.stage = 'ready'; state.ts = Date.now()
    push('ready', 'bundle ready ' + state.buildId, { listeners: state.listeners })
  }
  try {
    var mod = require(%s)
    globalThis.__hs2PilotDevModule = mod
    if (mod && typeof mod.start === 'function') {
      var r = mod.start({ buildId: mod.BUILD_ID })
      if (r && r.buildId) globalThis.__hs2PilotDevReady(r.buildId, r.listeners)
    } else {
      push('runtime_error', 'bundle did not export start()')
      state.stage = 'runtime_error'
    }
  } catch (e) {
    state.stage = 'runtime_error'; state.ready = false; state.ts = Date.now()
    push('runtime_error', (e && e.message) ? e.message : String(e))
  }
})()
`, string(bLit))
	initPath := filepath.Join(testDir, "init.js")
	if err := config.AtomicWrite(initPath, []byte(strings.TrimSpace(js)+"\n"), 0600); err != nil {
		return "", err
	}
	return initPath, nil
}
