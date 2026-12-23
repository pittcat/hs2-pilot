package devcfg

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"hs2-pilot/internal/config"
	"hs2-pilot/internal/protocol"
)

func TestBizEventPaginationAndFilters(t *testing.T) {
	mk := func(i int, typ string) map[string]any {
		return map[string]any{
			"seq": i, "cursor": "rt-a:" + strconvItoa(i), "ts": 1000 + i, "runtimeId": "rt-a",
			"buildId": "b1", "type": typ, "name": "hk-" + typ, "data": map[string]any{"token": "secret", "v": i}, "source": "physical",
		}
	}
	st := &statusPayload{
		RuntimeID: "rt-a", BizDropped: 3,
		BizEvents: []map[string]any{mk(5, "hotkey"), mk(6, "window"), mk(7, "hotkey"), mk(8, "application"), mk(9, "hotkey")},
	}
	// Incremental after rt-a:5 with types=[hotkey] -> returns 7 and 9.
	p := buildBizEventPage(st, EventOpts{After: "rt-a:5", Limit: 10, Types: []string{"hotkey"}}, "rt-a", 5)
	items := p["items"].([]map[string]any)
	if len(items) != 2 || items[0]["seq"] != 7 || items[1]["seq"] != 9 {
		t.Fatalf("unexpected filtered events: %+v", items)
	}
	if p["dropped"] != 3 || p["droppedSinceAfter"] == nil {
		t.Fatalf("dropped fields missing: %+v", p)
	}
	d0 := items[0]["data"].(map[string]any)
	if d0["token"] != "<redacted>" {
		t.Fatalf("secret in event data not redacted: %+v", d0)
	}
	// Re-poll with nextCursor must not return items 7/9 again.
	next := p["nextCursor"].(string)
	p2 := buildBizEventPage(st, EventOpts{After: next, Limit: 10, Types: []string{"hotkey"}}, "rt-a", 9)
	if len(p2["items"].([]map[string]any)) != 0 {
		t.Fatalf("cursor re-poll duplicated events: %+v", p2)
	}
	// Cross runtime reset.
	stB := &statusPayload{RuntimeID: "rt-b", BizEvents: []map[string]any{mk(1, "hotkey")}}
	p3 := buildBizEventPage(stB, EventOpts{After: next, Limit: 20}, "rt-a", 9)
	if p3["reset"] != true || len(p3["items"].([]map[string]any)) != 1 {
		t.Fatalf("biz cursor reset failed: %+v", p3)
	}
}

func TestInventoryCountsActiveAndCoverage(t *testing.T) {
	bid := "b1"
	st := &statusPayload{
		RuntimeID: "rt-1", BuildID: &bid, Ready: true,
		Resources: []map[string]any{
			{"id": "hk1", "kind": "hotkey", "active": true, "triggerCount": 2},
			{"id": "hk2", "kind": "hotkey", "active": false, "triggerCount": 5},
			{"id": "tm1", "kind": "timer", "active": true, "triggerCount": 0},
		},
	}
	inv := inventoryFromStatus(st)
	counts := inv["counts"].(map[string]int)
	if counts["hotkey"] != 1 || counts["timer"] != 1 || counts["watcher"] != 0 {
		t.Fatalf("active counts wrong: %+v", counts)
	}
	if inv["coverage"] != "instrumented resources only" {
		t.Fatalf("coverage string mismatch: %v", inv["coverage"])
	}
}

func TestSDKBridgeLifecycleInNode(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node unavailable")
	}
	tmp := t.TempDir()
	// Use fake require for bundle and sdk path so we run bootstrap against a real bundle built from examples via build-config? Simpler: fake module testing bootstrap API directly.
	bundlePath := filepath.Join(tmp, "bundle.js")
	if err := os.WriteFile(bundlePath, []byte("// fake"), 0600); err != nil {
		t.Fatal(err)
	}
	initPath, err := Setup(tmp, bundlePath)
	if err != nil {
		t.Fatal(err)
	}
	driver := `
global.hs = { ipc: { start() {} } };
const Module = require('module');
const origLoad = Module._load;
let mode = 'ok';
let destroyed = 0;
const fakeHandle = { destroy() { destroyed++; } };
Module._load = function(req, parent, isMain) {
  if (req === ` + mustJSON(bundlePath) + `) {
    return { BUILD_ID: 'b-sdk', start() {
      const api = globalThis.__hs2PilotDevAPI;
      api.registerResource('hotkey', 'hk-a', 'hotkey A', fakeHandle);
      if (mode === 'fail-partial') throw new Error('boom after register');
      // Duplicate id must throw and NOT increase resource count or call handle.
      let dupErr = '';
      try { api.registerResource('hotkey', 'hk-a', 'dup', fakeHandle); } catch (e) { dupErr = e.message; }
      api.markTriggered('hk-a', { source: 'physical' });
      api.markTriggered('hk-a', { source: 'direct' });
      api.emit('window', 'focus-changed', { wid: 1 });
      return { buildId: 'b-sdk', listeners: 1, dupErr };
    } };
  }
  return origLoad.apply(this, arguments);
};
require(` + mustJSON(initPath) + `);
const api = globalThis.__hs2PilotDevAPI;
const st = globalThis.__hs2PilotDev;
const resBeforeStop = JSON.parse(JSON.stringify(st.resources));
const bizBeforeStop = st.bizEvents.length;
api.stopResources();
api.stopResources(); // idempotent second stop must not double-destroy
process.stdout.write(JSON.stringify({
  resCount: resBeforeStop.length, triggerCount: resBeforeStop[0].triggerCount,
  bizCount: bizBeforeStop, activeAfterStop: st.resources[0].active, destroyedAfterTwoStops: destroyed,
  dupWarnLogged: st.events.some(e => e.stage === 'sdk' && e.level === 'warn'),
}));
`
	driverPath := filepath.Join(tmp, "sdk-driver.cjs")
	os.WriteFile(driverPath, []byte(driver), 0600)
	out, err := exec.Command(node, driverPath).CombinedOutput()
	if err != nil {
		t.Fatalf("node driver failed: %v: %s", err, out)
	}
	got := parseLastJSON(string(out))
	if got == nil {
		t.Fatalf("no json from driver: %s", out)
	}
	if got["resCount"].(float64) != 1 || got["triggerCount"].(float64) != 2 {
		t.Fatalf("duplicate registration changed resources or trigger count wrong: %v", got)
	}
	// 2 markTriggered events + 1 explicit emit = 3 business events.
	if got["bizCount"].(float64) != 3 {
		t.Fatalf("semantic business event count expected 3, got %v", got)
	}
	if got["activeAfterStop"] != false || got["destroyedAfterTwoStops"].(float64) != 1 || got["dupWarnLogged"] != true {
		t.Fatalf("stop cleanup/idempotency/dup warn failed: %v", got)
	}

	// Partial init failure must clean up registered handle automatically.
	driver2 := `
let destroyed = 0;
global.hs = { ipc: { start() {} } };
const Module = require('module');
const origLoad = Module._load;
const fakeHandle = { destroy() { destroyed++; } };
Module._load = function(req, parent, isMain) {
  if (req === ` + mustJSON(bundlePath) + `) {
    return { BUILD_ID: 'b-fail', start() {
      globalThis.__hs2PilotDevAPI.registerResource('hotkey', 'hk-part', 'partial', fakeHandle);
      throw new Error('boom after register');
    } };
  }
  return origLoad.apply(this, arguments);
};
require(` + mustJSON(initPath) + `);
process.stdout.write(JSON.stringify({ stage: globalThis.__hs2PilotDev.stage, active: globalThis.__hs2PilotDev.resources[0].active, destroyed: destroyed }));
`
	driver2Path := filepath.Join(tmp, "sdk-driver2.cjs")
	os.WriteFile(driver2Path, []byte(driver2), 0600)
	out2, err := exec.Command(node, driver2Path).CombinedOutput()
	if err != nil {
		t.Fatalf("node partial failure driver failed: %v: %s", err, out2)
	}
	got2 := parseLastJSON(string(out2))
	if got2["stage"] != "runtime_error" || got2["active"] != false || got2["destroyed"] != float64(1) {
		t.Fatalf("partial init failure did not clean up registered resource: %v (out %s)", got2, out2)
	}
}

func TestManagerEventsAndInventoryValidation(t *testing.T) {
	mgr := &Manager{Cfg: config.Config{DevEnabled: true}, Caller: &recordingCaller{fn: func(op string, a map[string]any) any {
		return map[string]any{"status": map[string]any{"runtimeId": "rt-1", "bizEvents": []any{}}}
	}}}
	_, err := mgr.Events(context.Background(), EventOpts{Limit: 0})
	if err != nil {
		t.Fatalf("default limit should work: %v", err)
	}
	for _, opts := range []EventOpts{{Limit: 101}, {Limit: -1}, {After: "garbage-cursor"}, {Types: []string{""}}} {
		_, err := mgr.Events(context.Background(), opts)
		var ce *protocol.CodedError
		if !errors.As(err, &ce) || ce.Code != "INVALID_ARGUMENT" {
			t.Fatalf("expected INVALID_ARGUMENT for %+v, got %v", opts, err)
		}
	}
	inv, err := mgr.Inventory(context.Background())
	if err != nil || inv["coverage"] != "instrumented resources only" {
		t.Fatalf("inventory call failed: %v %v", err, inv)
	}
}
