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
	js := fmt.Sprintf(`// hs2-pilot isolated test bootstrap v2 — generated; IPC starts first.
hs.ipc.start()
;(function () {
  var runtimeId = 'rt-' + Date.now().toString(36) + '-' + Math.floor(Math.random() * 1e9).toString(36)
  var events = []
  var traces = []
  var resources = []
  var bizEvents = []
  var dropped = 0
  var bizDropped = 0
  var nextSeq = 1
  var nextBizSeq = 1
  var bytesUsed = 0
  var SOFT_BYTES = 256 * 1024
  var BIZ_SOFT_BYTES = 128 * 1024
  var MAX_EVENTS = 200
  var MAX_BIZ = 200
  var bizBytes = 0
  var consoleWrapped = false
  var inConsole = false
  var hexRe = /\b[0-9a-fA-F]{32,}\b/g

  function cleanStr(s, maxLen) {
    return String(s == null ? '' : s).replace(hexRe, '<redacted>').slice(0, maxLen)
  }
  function jsonClamped(v, maxBytes) {
    var seen = []
    function walk(x, depth) {
      if (x === null || x === undefined) return null
      var t = typeof x
      if (t === 'number') return isFinite(x) ? x : String(x)
      if (t === 'boolean') return x
      if (t === 'string') return x.length > 200 ? x.slice(0, 200) + '...' : x
      if (t !== 'object') return cleanStr(String(x), 100)
      if (depth > 4 || seen.indexOf(x) !== -1) return '[circular-or-deep]'
      seen.push(x)
      var out
      if (Array.isArray(x)) {
        out = []
        for (var i = 0; i < x.length && i < 20; i++) out.push(walk(x[i], depth + 1))
        if (x.length > 20) out.push('[+' + (x.length - 20) + ' more]')
      } else {
        out = {}
        var keys = Object.keys(x).slice(0, 20)
        for (var k = 0; k < keys.length; k++) {
          var key = keys[k]
          if (/token|secret|password|credential/i.test(key)) { out[key] = '<redacted>'; continue }
          try { out[key] = walk(x[key], depth + 1) } catch (_) { out[key] = '<unreadable>' }
        }
      }
      seen.pop()
      return out
    }
    var safe
    try { safe = walk(v, 0) } catch (_) { safe = { error: 'serialization failed' } }
    var s = ''
    try { s = JSON.stringify(safe) } catch (_) { return { error: 'json failed' } }
    if (s.length <= maxBytes) return safe
    return { truncated: true, preview: s.slice(0, Math.max(0, maxBytes - 100)) }
  }
  function stackList(e) {
    if (!e || !e.stack) return []
    var lines = String(e.stack).split('\n')
    var out = []
    for (var i = 0; i < lines.length && out.length < 20; i++) {
      var l = cleanStr(lines[i].replace(/^\s+at\s+/, '').trim(), 220)
      if (l) out.push(l)
    }
    return out
  }
  var state = {
    runtimeId: runtimeId, buildId: null, ready: false, listeners: 0, stage: 'boot', ts: Date.now(),
    events: events, dropped: 0, traces: traces, resources: resources, bizEvents: bizEvents, bizDropped: 0, scenarioCatalog: null,
    capabilities: { unhandledAsyncErrors: 'unavailable', consoleCapture: false, coverage: 'SDK-registered resources and bootstrap/instrumented events only' }
  }
  function levelForStage(stage) {
    if (stage === 'runtime_error' || stage === 'runtime_init' || stage === 'error') return 'error'
    if (stage === 'warn' || stage === 'warning') return 'warn'
    return 'info'
  }
  function pushEvent(level, stage, message, data, stack, extra) {
    var seq = nextSeq++
    var ev = {
      seq: seq, cursor: runtimeId + ':' + seq, ts: Date.now(), runtimeId: runtimeId,
      buildId: state.buildId, level: level || 'info', stage: String(stage || 'business').slice(0, 40),
      message: cleanStr(message, 300), data: data === undefined ? null : jsonClamped(data, 2048),
      stack: Array.isArray(stack) ? stack.slice(0, 20) : []
    }
    if (extra && typeof extra === 'object') {
      if (extra.traceId) ev.traceId = cleanStr(extra.traceId, 80)
      if (extra.resourceId) ev.resourceId = cleanStr(extra.resourceId, 80)
    }
    var sz = 0
    try { sz = JSON.stringify(ev).length } catch (_) {}
    events.push(ev)
    bytesUsed += sz
    while (events.length > MAX_EVENTS || (bytesUsed > SOFT_BYTES && events.length > 1)) {
      var old = events.shift()
      try { bytesUsed -= JSON.stringify(old).length } catch (_) { bytesUsed = 0 }
      dropped++
    }
    state.dropped = dropped
    state.ts = ev.ts
    return ev
  }
  function pushBiz(type, name, data, source, extra) {
    var seq = nextBizSeq++
    var ev = {
      seq: seq, cursor: runtimeId + ':' + seq, ts: Date.now(), runtimeId: runtimeId,
      buildId: state.buildId, type: cleanStr(type || 'business', 40), name: cleanStr(name || '', 120),
      data: data === undefined ? null : jsonClamped(data, 2048), source: cleanStr(source || 'script', 40)
    }
    if (extra && typeof extra === 'object') {
      if (extra.traceId) ev.traceId = cleanStr(extra.traceId, 80)
      if (extra.resourceId) ev.resourceId = cleanStr(extra.resourceId, 80)
    }
    var sz = 0
    try { sz = JSON.stringify(ev).length } catch (_) {}
    bizEvents.push(ev)
    bizBytes += sz
    while (bizEvents.length > MAX_BIZ || (bizBytes > BIZ_SOFT_BYTES && bizEvents.length > 1)) {
      var old = bizEvents.shift()
      try { bizBytes -= JSON.stringify(old).length } catch (_) { bizBytes = 0 }
      bizDropped++
    }
    state.bizDropped = bizDropped
    return ev
  }
  function findTrace(tid) {
    for (var i = 0; i < traces.length; i++) if (traces[i].traceId === tid) return traces[i]
    return null
  }
  function traceStart(name, traceId) {
    var tid = traceId ? cleanStr(traceId, 80) : ('trace-' + Date.now().toString(36) + '-' + Math.floor(Math.random() * 1e6).toString(36))
    var tr = { traceId: tid, name: cleanStr(name, 80), startTs: Date.now(), lastTs: Date.now(), endTs: null, durationMs: null, ok: null, steps: [] }
    traces.push(tr)
    while (traces.length > 50) traces.shift()
    return tid
  }
  function traceStep(traceId, step, data) {
    var tr = findTrace(traceId)
    if (!tr || tr.steps.length >= 50) return false
    var now = Date.now()
    tr.steps.push({ step: cleanStr(step, 60), ts: now, durationMs: now - tr.lastTs, data: data === undefined ? null : jsonClamped(data, 1024) })
    tr.lastTs = now
    return true
  }
  function traceEnd(traceId, ok, data) {
    var tr = findTrace(traceId)
    if (!tr) return false
    tr.endTs = Date.now()
    tr.durationMs = tr.endTs - tr.startTs
    tr.ok = !!ok
    tr.result = data === undefined ? null : jsonClamped(data, 1024)
    pushEvent(tr.ok ? 'info' : 'error', 'trace', tr.name + ' finished ok=' + tr.ok, { traceId: traceId, durationMs: tr.durationMs }, null, { traceId: traceId })
    return true
  }
  function reportCallbackError(resourceId, traceId, e) {
    pushEvent('error', 'callback', (e && e.message) ? e.message : String(e), { resourceId: resourceId, errorName: e && e.name || 'Error' }, stackList(e), { traceId: traceId, resourceId: resourceId })
    pushBiz('error', 'callback_error', { message: cleanStr(e && e.message || e, 200) }, 'sdk', { traceId: traceId, resourceId: resourceId })
  }
  function wrapCallback(resourceId, fn) {
    var rid = cleanStr(resourceId, 80)
    return function () {
      var tid = traceStart('callback:' + rid, null)
      var self = this
      try {
        var r = fn.apply(self, arguments)
        if (r && typeof r.then === 'function') {
          return r.then(function (v) { traceEnd(tid, true, null); return v }, function (e) {
            reportCallbackError(rid, tid, e)
            traceEnd(tid, false, { message: cleanStr(e && e.message || e, 200) })
            return undefined
          })
        }
        traceEnd(tid, true, null)
        return r
      } catch (e) {
        reportCallbackError(rid, tid, e)
        traceEnd(tid, false, { message: cleanStr(e && e.message || e, 200) })
        return undefined
      }
    }
  }
  function enableConsoleCapture() {
    if (consoleWrapped || !globalThis.console) return true
    var levels = ['log', 'info', 'warn', 'error']
    var mapLevel = { log: 'info', info: 'info', warn: 'warn', error: 'error' }
    for (var i = 0; i < levels.length; i++) {
      (function (name) {
        var orig = console[name]
        if (typeof orig !== 'function') return
        console[name] = function () {
          try { orig.apply(console, arguments) } catch (_) {}
          if (inConsole) return
          inConsole = true
          try {
            var args = []
            for (var j = 0; j < arguments.length && j < 8; j++) args.push(arguments[j])
            var first = args.length > 0 && typeof args[0] === 'string' ? args[0] : (args.length ? JSON.stringify(jsonClamped(args[0], 400)) : '')
            pushEvent(mapLevel[name], 'console', first, { args: args }, null)
          } catch (_) {} finally { inConsole = false }
        }
      })(levels[i])
    }
    consoleWrapped = true
    state.capabilities.consoleCapture = true
    return true
  }

  var resourceHandles = []
  function findResource(id) {
    for (var i = 0; i < resources.length; i++) if (resources[i].id === id) return resources[i]
    return null
  }
  function sdkRegister(kind, id, description, handle) {
    if (kind !== 'hotkey' && kind !== 'watcher' && kind !== 'timer') {
      throw new Error('unsupported SDK resource kind: ' + String(kind))
    }
    if (typeof id !== 'string' || id.length === 0 || id.length > 80) {
      throw new Error('SDK resource id must be a string of 1..80 characters')
    }
    var existing = findResource(id)
    if (existing) {
      pushEvent('warn', 'sdk', 'duplicate SDK resource id rejected: ' + id, { resourceId: id, kind: kind }, null)
      throw new Error('duplicate SDK resource id: ' + id)
    }
    if (resources.length >= 100) {
      throw new Error('SDK resource registry capacity (100) exceeded')
    }
    var entry = {
      id: id, kind: kind, description: cleanStr(description || '', 120), registeredAt: Date.now(),
      triggerCount: 0, lastTriggeredAt: null, active: true
    }
    resources.push(entry)
    resourceHandles.push({ id: id, handle: handle })
    return handle
  }
  function sdkMarkTriggered(id, data) {
    var entry = findResource(id)
    if (!entry || !entry.active) {
      pushEvent('warn', 'sdk', 'markTriggered on unknown or inactive resource: ' + id, { resourceId: id }, null)
      return false
    }
    entry.triggerCount = (entry.triggerCount || 0) + 1
    entry.lastTriggeredAt = Date.now()
    var src = (data && typeof data.source === 'string') ? data.source : 'script'
    pushBiz(entry.kind, entry.id, data === undefined ? {} : data, src, { resourceId: entry.id })
    return true
  }
  function sdkStop() {
    for (var i = 0; i < resourceHandles.length; i++) {
      var rec = resourceHandles[i]
      var entry = findResource(rec.id)
      if (!entry || !entry.active) continue
      var h = rec.handle
      try {
        if (h && typeof h.destroy === 'function') h.destroy()
        else if (h && typeof h.stop === 'function') h.stop()
        else if (h && typeof h.disable === 'function') h.disable()
        else if (h && typeof h.close === 'function') h.close()
        entry.active = false
      } catch (e) {
        pushEvent('error', 'sdk', 'failed to stop SDK resource ' + rec.id + ': ' + (e && e.message || e), { resourceId: rec.id }, stackList(e))
      }
    }
    resourceHandles = []
    var activeCount = 0
    for (var j = 0; j < resources.length; j++) if (resources[j].active) activeCount++
    state.listeners = activeCount
    return true
  }

  globalThis.__hs2PilotDev = state
  globalThis.__hs2PilotDevAPI = {
    log: pushEvent, emit: pushBiz, traceStart: traceStart, traceStep: traceStep, traceEnd: traceEnd,
    wrapCallback: wrapCallback, enableConsoleCapture: enableConsoleCapture, jsonClamped: jsonClamped,
    registerResource: sdkRegister, markTriggered: sdkMarkTriggered, stopResources: sdkStop
  }
  globalThis.__hs2PilotDevEvent = function (stage, message, data) { pushEvent(levelForStage(stage), stage, message, data, null) }
  globalThis.__hs2PilotDevReady = function (buildId, listeners) {
    state.buildId = String(buildId)
    state.listeners = Number(listeners || 0)
    state.ready = true
    state.stage = 'ready'
    state.ts = Date.now()
    pushEvent('info', 'ready', 'bundle ready ' + state.buildId, { listeners: state.listeners }, null)
  }
  try {
    var mod = require(%s)
    globalThis.__hs2PilotDevModule = mod
    if (mod && mod.SCENARIO_CATALOG) state.scenarioCatalog = mod.SCENARIO_CATALOG
    if (mod && mod.BUILD_ID) state.buildId = String(mod.BUILD_ID)
    if (mod && typeof mod.start === 'function') {
      var r = mod.start({ buildId: state.buildId || mod.BUILD_ID })
      if (r && typeof r.then === 'function') {
        r.then(function (res) {
          if (res && res.buildId) globalThis.__hs2PilotDevReady(res.buildId, res.listeners)
          else pushEvent('error', 'runtime_init', 'bundle start() promise resolved without buildId', null, null)
        }, function (e) {
          state.stage = 'runtime_error'; state.ready = false; state.ts = Date.now()
          try { sdkStop() } catch (_) {}
          pushEvent('error', 'runtime_init', (e && e.message) ? e.message : String(e), { async: true }, stackList(e))
        })
      } else if (r && r.buildId) {
        globalThis.__hs2PilotDevReady(r.buildId, r.listeners)
      } else {
        pushEvent('error', 'runtime_init', 'bundle start() did not return buildId', null, null)
      }
    } else {
      try { sdkStop() } catch (_) {}
      pushEvent('error', 'runtime_init', 'bundle did not export start()', null, null)
      state.stage = 'runtime_error'
    }
  } catch (e) {
    state.stage = 'runtime_error'; state.ready = false; state.ts = Date.now()
    try { sdkStop() } catch (_) {}
    pushEvent('error', 'runtime_init', (e && e.message) ? e.message : String(e), { errorName: e && e.name || 'Error' }, stackList(e))
  }
})()
`, string(bLit))
	initPath := filepath.Join(testDir, "init.js")
	if err := config.AtomicWrite(initPath, []byte(strings.TrimSpace(js)+"\n"), 0600); err != nil {
		return "", err
	}
	return initPath, nil
}
