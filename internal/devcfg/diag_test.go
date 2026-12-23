package devcfg

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"hs2-pilot/internal/bridge"
	"hs2-pilot/internal/config"
	"hs2-pilot/internal/protocol"
)

func strconvItoa(n int) string { return strconv.Itoa(n) }
func sha256SumHex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func makeStatus(rt string, seqs []int, opts DiagnosticsOpts) *statusPayload {
	_ = opts
	evs := []map[string]any{}
	for i, s := range seqs {
		lvl := "info"
		stage := "loaded"
		if i%2 == 1 {
			lvl = "warn"
			stage = "callback"
		}
		evs = append(evs, map[string]any{
			"seq": s, "cursor": rt + ":" + jsonInt(s), "ts": 1000 + s, "runtimeId": rt,
			"buildId": "b-one", "level": lvl, "stage": stage, "message": "msg-" + jsonInt(s),
			"data": map[string]any{"i": s}, "stack": []any{},
		})
	}
	bid := "b-one"
	return &statusPayload{RuntimeID: rt, BuildID: &bid, Ready: true, Stage: "ready", Events: evs}
}

func jsonInt(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestDiagnosticsCursorsFiltersResetAndDropped(t *testing.T) {
	st := makeStatus("rt-1", []int{10, 11, 12, 13, 14, 15}, DiagnosticsOpts{})
	// Initial tail limit 3 -> returns seq 13,14,15.
	p1 := buildDiagnosticsPage(st, "/tmp/bundle.js", DiagnosticsOpts{Limit: 3}, "", 0, nil)
	items := p1["items"].([]map[string]any)
	if len(items) != 3 || items[0]["seq"] != 13 || p1["nextCursor"] != "rt-1:15" {
		t.Fatalf("unexpected first page: %+v", p1)
	}
	// Poll after rt-1:15 with no new events -> empty, nextCursor stays rt-1:15.
	p2 := buildDiagnosticsPage(st, "/tmp/bundle.js", DiagnosticsOpts{Limit: 20, After: "rt-1:15"}, "rt-1", 15, nil)
	if len(p2["items"].([]map[string]any)) != 0 || p2["nextCursor"] != "rt-1:15" {
		t.Fatalf("poll after end should be empty and not advance: %+v", p2)
	}
	// Add seq 16 (warn) and 17 (info); filter levels=[warn] after rt-1:15 -> returns 16 and advances past 17 on end.
	st.Events = append(st.Events,
		map[string]any{"seq": 16, "cursor": "rt-1:16", "ts": 1016, "level": "warn", "stage": "callback", "message": "warn16"},
		map[string]any{"seq": 17, "cursor": "rt-1:17", "ts": 1017, "level": "info", "stage": "loaded", "message": "info17"},
	)
	p3 := buildDiagnosticsPage(st, "/tmp/bundle.js", DiagnosticsOpts{Limit: 20, After: "rt-1:15", Levels: []string{"warn"}}, "rt-1", 15, nil)
	p3Items := p3["items"].([]map[string]any)
	if len(p3Items) != 1 || p3Items[0]["seq"] != 16 || p3["nextCursor"] != "rt-1:16" {
		t.Fatalf("filtered incremental cursor wrong: %+v", p3)
	}
	// Repeated request with returned nextCursor must not return already-consumed events and advances past filtered tail.
	p4 := buildDiagnosticsPage(st, "/tmp/bundle.js", DiagnosticsOpts{Limit: 20, After: p3["nextCursor"].(string), Levels: []string{"warn"}}, "rt-1", 16, nil)
	if len(p4["items"].([]map[string]any)) != 0 || p4["nextCursor"] != "rt-1:17" {
		t.Fatalf("duplicate event delivered on cursor replay: %+v", p4)
	}
	// Cross-runtime cursor -> reset:true and current buffer.
	st2 := makeStatus("rt-2", []int{1, 2}, DiagnosticsOpts{})
	p5 := buildDiagnosticsPage(st2, "/tmp/bundle.js", DiagnosticsOpts{Limit: 20, After: "rt-1:16"}, "rt-1", 16, nil)
	if p5["reset"] != true || len(p5["items"].([]map[string]any)) != 2 || p5["nextCursor"] != "rt-2:2" {
		t.Fatalf("cross-runtime reset failed: %+v", p5)
	}
	// Ring eviction: oldest seq is 10 while afterSeq is 5 -> droppedSinceAfter = 4.
	p6 := buildDiagnosticsPage(st, "/tmp/bundle.js", DiagnosticsOpts{Limit: 20, After: "rt-1:5"}, "rt-1", 5, nil)
	if p6["droppedSinceAfter"] != 4 {
		t.Fatalf("droppedSinceAfter expected 4, got %v", p6["droppedSinceAfter"])
	}
}

func TestSourceMapVLQAndStackMapping(t *testing.T) {
	// Segment AAIE: genCol 0 -> src 0, origLine 4 (line 5), origCol 2 (col 3).
	sm, err := ParseSourceMap([]byte(`{"version":3,"sources":["src/bundle.ts"],"mappings":"AAIE"}`))
	if err != nil {
		t.Fatal(err)
	}
	src, line, col, ok := sm.Lookup(1, 1)
	if !ok || src != "src/bundle.ts" || line != 5 || col != 3 {
		t.Fatalf("lookup mismatch: %s %d %d %v", src, line, col, ok)
	}
	// HS2 CommonJS loader adds +1 line: stack reports 2:1 for generated line 1 col 1.
	mapped, raw, anyMapped := MapStack(sm, []string{"innerFn@file:///tmp/proj/dist/bundle.js:2:1", "eval code"}, "/tmp/proj/dist/bundle.js")
	if !anyMapped || len(raw) != 2 || raw[0] != "innerFn@file:///tmp/proj/dist/bundle.js:2:1" {
		t.Fatalf("unexpected map result: %v %v %v", mapped, raw, anyMapped)
	}
	if mapped[0] != "innerFn (src/bundle.ts:5:3)" || mapped[1] != "eval code" {
		t.Fatalf("unexpected mapped frames: %v", mapped)
	}
}

func TestBootstrapJSBehaviorInNode(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node unavailable")
	}
	tmp := t.TempDir()
	bundlePath := filepath.Join(tmp, "fake-bundle.js")
	if err := os.WriteFile(bundlePath, []byte("module.exports = {};"), 0600); err != nil {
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
Module._load = function(req, parent, isMain) {
  if (req === ` + mustJSON(bundlePath) + `) {
    return { BUILD_ID: 'b-node-test', start() {
      const api = globalThis.__hs2PilotDevAPI;
      api.enableConsoleCapture();
      for (let i = 0; i < 250; i++) api.log('info', 'fill', 'm' + i, { token: 'abcdef0123456789abcdef0123456789' });
      console.warn('hello-from-test');
      const w = api.wrapCallback('hk-1', () => { throw new Error('sync-cb-boom'); });
      w();
      return { buildId: 'b-node-test', listeners: 1 };
    } };
  }
  return origLoad.apply(this, arguments);
};
require(` + mustJSON(initPath) + `);
setTimeout(() => {
  const st = globalThis.__hs2PilotDev;
  const cbErrors = st.events.filter(e => e.stage === 'callback' && e.level === 'error');
  const conLogs = st.events.filter(e => e.stage === 'console');
  process.stdout.write(JSON.stringify({
    runtimeId: st.runtimeId, ready: st.ready, buildId: st.buildId,
    count: st.events.length, dropped: st.dropped, firstSeq: st.events[0].seq,
    cbErrCount: cbErrors.length, cbStackLen: cbErrors[0] ? cbErrors[0].stack.length : 0,
    conLogCount: conLogs.length, secretRedactedInData: JSON.stringify(st.events).indexOf('abcdef0123456789abcdef0123456789') === -1,
    unhandled: st.capabilities.unhandledAsyncErrors,
  }));
}, 50);
`
	driverPath := filepath.Join(tmp, "driver.cjs")
	if err := os.WriteFile(driverPath, []byte(driver), 0600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, driverPath).CombinedOutput()
	if err != nil {
		t.Fatalf("node bootstrap driver failed: %v: %s", err, out)
	}
	got := parseLastJSON(string(out))
	if got == nil {
		t.Fatalf("parse driver output %s", out)
	}
	if got["ready"] != true || got["buildId"] != "b-node-test" {
		t.Fatalf("bootstrap did not mark ready: %v", got)
	}
	if got["count"].(float64) > 200 || got["dropped"].(float64) < 50 {
		t.Fatalf("ring buffer cap/dropped wrong: %v", got)
	}
	if got["firstSeq"].(float64) != got["dropped"].(float64)+1 {
		t.Fatalf("seq/cursor continuity after eviction broken: %v", got)
	}
	if got["cbErrCount"].(float64) != 1 || got["conLogCount"].(float64) != 1 || got["secretRedactedInData"] != true {
		t.Fatalf("callback/console/redaction behavior wrong: %v", got)
	}
	if got["unhandled"] != "unavailable" {
		t.Fatalf("unhandledAsyncErrors must be honest: %v", got)
	}
}

func mustJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

type recordingCaller struct {
	mu    sync.Mutex
	ops   []string
	fn    func(op string, args map[string]any) any
	calls []map[string]any
}

func (r *recordingCaller) Call(ctx context.Context, op string, args map[string]any) (any, error) {
	r.mu.Lock()
	r.ops = append(r.ops, op)
	r.calls = append(r.calls, args)
	r.mu.Unlock()
	if r.fn != nil {
		v := r.fn(op, args)
		if err, ok := v.(error); ok {
			return nil, err
		}
		return v, nil
	}
	return map[string]any{}, nil
}

func TestDiagnoseRulesAndReadOnly(t *testing.T) {
	baseSt := func() *statusPayload {
		bid := "b-run1"
		return &statusPayload{
			RuntimeID: "rt-1", BuildID: &bid, Ready: true, Stage: "ready", Listeners: 1,
			Events: []map[string]any{}, Resources: []map[string]any{},
			Capabilities: map[string]any{"unhandledAsyncErrors": "unavailable"},
		}
	}
	findCode := func(out map[string]any, code string) map[string]any {
		for _, f := range out["findings"].([]map[string]any) {
			if f["code"] == code {
				return f
			}
		}
		return nil
	}

	// Healthy baseline.
	healthyIn := diagInput{DevEnabled: true, Status: baseSt(), Health: map[string]any{"accessibility": true, "ipcListening": true}, RequestID: "req-1", TraceID: "trace-1"}
	hOut := diagnoseCore(healthyIn)
	if hOut["verdict"] != "healthy" || hOut["failureStage"] != "none" {
		t.Fatalf("healthy baseline failed: %+v", hOut)
	}

	// Rule: typecheck failure.
	inBuild := healthyIn
	inBuild.LastBuild = map[string]any{"ok": false, "stage": "typecheck", "buildId": "b-bad", "code": "CONFIG_BUILD_FAILED",
		"diagnostics": []any{map[string]any{"file": "src/bundle.ts", "line": 7, "column": 3, "code": "TS2322"}}}
	bOut := diagnoseCore(inBuild)
	fB := findCode(bOut, "TYPECHECK_FAILED")
	if bOut["verdict"] != "failed" || bOut["failureStage"] != "build" || fB == nil || fB["status"] != "confirmed" {
		t.Fatalf("typecheck rule failed: %+v", bOut)
	}

	// Rule: candidate differs but not requested -> degraded confirmed CANDIDATE_NOT_DEPLOYED; requested mismatch -> failed BUILD_NOT_LOADED.
	inDep := healthyIn
	inDep.CandidateBuildID = "b-cand2"
	dOut := diagnoseCore(inDep)
	if dOut["verdict"] != "degraded" || findCode(dOut, "CANDIDATE_NOT_DEPLOYED") == nil {
		t.Fatalf("candidate stale rule failed: %+v", dOut)
	}
	inDep.OptBuildID = "b-cand2"
	if o := diagnoseCore(inDep); o["verdict"] != "failed" || o["failureStage"] != "deploy" || findCode(o, "BUILD_NOT_LOADED") == nil {
		t.Fatalf("explicit buildId mismatch rule failed: %+v", o)
	}

	// Rule: runtime init exception.
	stInit := baseSt()
	stInit.Stage = "runtime_error"
	stInit.Ready = false
	inInit := healthyIn
	inInit.Status = stInit
	inInit.LastReload = map[string]any{"code": "RUNTIME_INIT_FAILED", "previousRestoredFromDisk": true, "rollbackReloadVerified": true}
	inInit.DiagPage = map[string]any{"items": []map[string]any{
		{"cursor": "rt-1:3", "stage": "runtime_init", "level": "error", "message": "boom", "sourceMapped": true},
	}}
	iOut := diagnoseCore(inInit)
	if findCode(iOut, "RUNTIME_INIT_FAILED") == nil || iOut["verdict"] != "failed" {
		t.Fatalf("init failure rule failed: %+v", iOut)
	}

	// Rule: IPC unreachable separates confirmed unreachable from hypothesis cause.
	inIPC := healthyIn
	inIPC.Status = nil
	inIPC.StatusErr = "bridge failed"
	inIPC.LastReload = map[string]any{"code": "IPC_UNREACHABLE"}
	ipcOut := diagnoseCore(inIPC)
	if ipcOut["verdict"] != "inconclusive" || findCode(ipcOut, "IPC_UNREACHABLE") == nil || findCode(ipcOut, "IPC_STOPPED_OR_UNREACHABLE_AFTER_RELOAD") == nil {
		t.Fatalf("ipc rule failed: %+v", ipcOut)
	}

	// Rule: permission.
	inPerm := healthyIn
	inPerm.Health = map[string]any{"accessibility": false}
	if o := diagnoseCore(inPerm); findCode(o, "ACCESSIBILITY_PERMISSION_MISSING") == nil || o["failureStage"] != "permission" {
		t.Fatalf("permission rule failed: %+v", o)
	}

	// Rule: hotkey registered but no trigger -> hypothesis + inconclusive.
	stHot := baseSt()
	stHot.Resources = []map[string]any{{"id": "hk", "kind": "hotkey", "triggerCount": 0}}
	inHot := healthyIn
	inHot.Status = stHot
	hHot := diagnoseCore(inHot)
	fHot := findCode(hHot, "HOTKEY_REGISTERED_NOT_TRIGGERED")
	if fHot == nil || fHot["status"] != "hypothesis" || hHot["verdict"] != "inconclusive" || len(hHot["missingEvidence"].([]string)) == 0 {
		t.Fatalf("hotkey no-trigger hypothesis rule failed: %+v", hHot)
	}

	// Rule: callback thrown (confirmed with cursor evidence) vs callback ran but UI unchanged.
	inCB := healthyIn
	inCB.DiagPage = map[string]any{"items": []map[string]any{
		{"cursor": "rt-1:18", "stage": "callback", "level": "error", "message": "cb boom", "buildId": "b-run1", "sourceMapped": true},
	}}
	inCB.BizEvents = []map[string]any{{"cursor": "rt-1:e2", "type": "error"}}
	cOut := diagnoseCore(inCB)
	fCB := findCode(cOut, "CALLBACK_THROWN")
	if fCB == nil || fCB["status"] != "confirmed" || cOut["failureStage"] != "business_callback" {
		t.Fatalf("callback thrown rule failed: %+v", cOut)
	}
	ev0 := fCB["evidence"].([]map[string]any)[0]
	if ev0["cursor"] != "rt-1:18" {
		t.Fatalf("callback finding must cite cursor evidence: %+v", fCB)
	}

	inAct := healthyIn
	inAct.BizEvents = []map[string]any{{"cursor": "rt-1:e1", "type": "hotkey", "source": "direct"}}
	inAct.LastTest = map[string]any{"runId": "run-t1", "results": []AttemptResult{{
		Attempt: 1, Verdict: VerdictFail, Restore: RestoreResult{Passed: true},
		Assertions: []AssertionResult{{Type: "focusedWindow", Passed: false, Evidence: []any{"rt-1:e1"}}},
	}}}
	aOut := diagnoseCore(inAct)
	if findCode(aOut, "CALLBACK_ACTION_FAILED") == nil {
		t.Fatalf("action failure rule failed: %+v", aOut)
	}

	// Rule: duplicate event count.
	inDup := healthyIn
	inDup.LastTest = map[string]any{"runId": "run-t2", "results": []AttemptResult{{
		Attempt: 1, Verdict: VerdictFail, Restore: RestoreResult{Passed: true},
		Assertions: []AssertionResult{{Type: "eventCount", Passed: false, Expected: 1, Actual: 2, Evidence: []any{"rt-1:e1", "rt-1:e2"}}},
	}}}
	dupOut := diagnoseCore(inDup)
	if findCode(dupOut, "EVENT_COUNT_MISMATCH") == nil || findCode(dupOut, "DUPLICATE_BINDING_OR_REPEAT_ACTION") == nil {
		t.Fatalf("duplicate event rule failed: %+v", dupOut)
	}

	// Rule: unknown write outcome.
	inUnk := healthyIn
	inUnk.LastReload = map[string]any{"code": "OUTCOME_UNKNOWN"}
	if o := diagnoseCore(inUnk); o["verdict"] != "inconclusive" || findCode(o, "WRITE_OUTCOME_UNKNOWN") == nil {
		t.Fatalf("outcome unknown rule failed: %+v", o)
	}

	// Rule: restore failed takes priority.
	inRes := healthyIn
	inRes.LastBuild = inBuild.LastBuild // also has build failure, restore must be first finding
	inRes.LastTest = map[string]any{"runId": "run-t3", "results": []AttemptResult{{
		Attempt: 2, Verdict: VerdictFail, Restore: RestoreResult{Passed: false, Details: []string{"window 42 frame unchanged failed"}},
	}}}
	rOut := diagnoseCore(inRes)
	rf0 := rOut["findings"].([]map[string]any)[0]
	if rf0["code"] != "RESTORE_FAILED" || rOut["failureStage"] != "restore" {
		t.Fatalf("restore failure must take priority: %+v", rOut)
	}

	// Rule: buffer overflow.
	stDrop := baseSt()
	stDrop.Dropped = 37
	stDrop.Events = []map[string]any{{"seq": 40, "cursor": "rt-1:40"}}
	inDrop := healthyIn
	inDrop.Status = stDrop
	dropOut := diagnoseCore(inDrop)
	if findCode(dropOut, "DIAGNOSTICS_BUFFER_OVERFLOW") == nil || dropOut["verdict"] != "degraded" {
		t.Fatalf("dropped overflow rule failed: %+v", dropOut)
	}

	// compareToBuildId with/without baseline evidence.
	inCmp := healthyIn
	inCmp.CompareToBuildID = "b-known"
	cMissing := diagnoseCore(inCmp)
	if cm := asMap(cMissing["comparison"]); cm["comparable"] != false {
		t.Fatalf("comparison without baseline must be comparable:false: %+v", cMissing["comparison"])
	}
	inCmp.CompareObs = map[string]any{"counts": map[string]any{"hotkey": 1}, "eventSignature": "hotkey,"}
	inCmp.CurrentObs = map[string]any{"counts": map[string]any{"hotkey": 2}, "eventSignature": "hotkey,hotkey,"}
	if cm := asMap(diagnoseCore(inCmp)["comparison"]); cm["comparable"] != true || len(cm["added"].([]map[string]any)) == 0 {
		t.Fatalf("comparison with baseline must compute added deltas: %+v", cm)
	}

	// Manager.Diagnose integration: only read-only bridge ops and includeTitle:false window queries.
	caller := &recordingCaller{}
	caller.fn = func(op string, args map[string]any) any {
		switch op {
		case "dev.status":
			return map[string]any{"status": map[string]any{"runtimeId": "rt-1", "buildId": "b-run1", "ready": true, "stage": "ready", "events": []any{}}}
		case "health":
			return map[string]any{"accessibility": true, "ipcListening": true}
		case "window.list":
			return []any{map[string]any{"id": 1, "title": "SHOULD-NOT-APPEAR"}}
		case "window.focused":
			return map[string]any{"id": 1, "title": "SECRET-TITLE"}
		case "screen.list":
			return []any{}
		}
		return map[string]any{}
	}
	mgr := &Manager{Cfg: config.Config{DevEnabled: true, DevTestConfigDir: t.TempDir()}, Caller: caller}
	inc := true
	res, err := mgr.Diagnose(context.Background(), DiagnoseOpts{IncludeState: &inc})
	if err != nil {
		t.Fatal(err)
	}
	for i, op := range caller.ops {
		if bridge.IsWriteOp(op) {
			t.Fatalf("diagnose performed write op %s (all ops: %v)", op, caller.ops)
		}
		switch op {
		case "dev.status", "health", "window.list", "window.focused", "screen.list":
		default:
			t.Fatalf("diagnose performed unexpected op %s", op)
		}
		if caller.calls[i]["includeTitle"] == true {
			t.Fatalf("diagnose requested window titles for op %s", op)
		}
	}
	rbBytes, _ := json.Marshal(res["stateReadback"])
	if strings.Contains(string(rbBytes), "SHOULD-NOT-APPEAR") || strings.Contains(string(rbBytes), "SECRET-TITLE") {
		t.Fatalf("window title leaked into stateReadback: %s", rbBytes)
	}
	_ = errors.New
}

func TestDebugExportIntegrityRedactionRetentionAndConcurrency(t *testing.T) {
	tmp := t.TempDir()
	caller := &recordingCaller{}
	secretHex := "0123456789abcdef0123456789abcdef"
	caller.fn = func(op string, args map[string]any) any {
		switch op {
		case "dev.status":
			bid := "b-exp"
			evs := []map[string]any{}
			biz := []map[string]any{}
			for i := 0; i < 20; i++ {
				evs = append(evs, map[string]any{
					"seq": i + 1, "cursor": "rt-e:" + jsonInt(i+1), "ts": 100, "level": "error", "stage": "callback",
					"message": "fail " + secretHex + " in /Users/pittcat/x", "data": map[string]any{"token": "plaintext-secret", "note": secretHex}, "stack": []any{},
				})
			}
			for i := 0; i < 200; i++ {
				data := map[string]any{}
				for k := 0; k < 20; k++ {
					data["k"+strconvItoa(k)] = strings.Repeat("x", 290)
				}
				biz = append(biz, map[string]any{
					"seq": i + 1, "cursor": "rt-e:e" + jsonInt(i+1), "ts": 200, "type": "hotkey", "name": "focus", "data": data, "source": "direct",
				})
			}
			return map[string]any{"status": map[string]any{
				"runtimeId": "rt-e", "buildId": &bid, "ready": true, "stage": "ready", "events": evs, "bizEvents": biz,
				"resources": []any{map[string]any{"id": "hk", "kind": "hotkey", "triggerCount": 3, "active": true}},
			}}
		case "health":
			return map[string]any{"accessibility": true, "ipcListening": true}
		case "window.list":
			return []any{map[string]any{"id": 9, "pid": 123, "title": "PRIVATE WINDOW TITLE"}}
		case "window.focused":
			return map[string]any{"id": 9}
		case "screen.list":
			return []any{map[string]any{"id": 1}}
		}
		return map[string]any{}
	}
	mgr := &Manager{Cfg: config.Config{DevEnabled: true, DevTestConfigDir: tmp}, Caller: caller, Dir: tmp, BundleID: "bundle-x", Version: "test"}

	// Pre-populate retention candidates: 24 recent run dirs + 1 ancient dir + 1 unrelated dir.
	diagRoot := filepath.Join(tmp, "diagnostics")
	for i := 0; i < 24; i++ {
		d := filepath.Join(diagRoot, "run-pre"+strconvItoa(i))
		os.MkdirAll(d, 0700)
		ts := time.Now().Add(time.Duration(-i) * time.Minute)
		os.Chtimes(d, ts, ts)
	}
	anc := filepath.Join(diagRoot, "run-ancient")
	os.MkdirAll(anc, 0700)
	oldT := time.Now().Add(-10 * 24 * time.Hour)
	os.Chtimes(anc, oldT, oldT)
	unrelated := filepath.Join(diagRoot, "versions")
	os.MkdirAll(unrelated, 0700)

	res, err := mgr.DebugExport(context.Background(), DebugExportOpts{TraceID: "trace-exp"})
	if err != nil {
		t.Fatal(err)
	}
	runID := res["runId"].(string)
	bundleDir := filepath.Join(tmp, "diagnostics", runID)
	entries, _ := os.ReadDir(bundleDir)
	if len(entries) != 7 {
		t.Fatalf("expected exactly 7 bundle files, got %d: %v", len(entries), entries)
	}
	manifestBytes, err := os.ReadFile(filepath.Join(bundleDir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest map[string]any
	json.Unmarshal(manifestBytes, &manifest)
	filesList := manifest["files"].([]any)
	if len(filesList) != 6 {
		t.Fatalf("manifest should hash the other 6 files: %v", filesList)
	}
	for _, f := range filesList {
		fm := asMap(f)
		b, rerr := os.ReadFile(filepath.Join(bundleDir, fm["name"].(string)))
		if rerr != nil {
			t.Fatalf("manifest lists missing file %v", fm["name"])
		}
		sum := sha256SumHex(b)
		if sum != fm["sha256"] {
			t.Fatalf("hash mismatch for %s", fm["name"])
		}
	}
	allB, _ := filepath.Glob(bundleDir + "/*")
	for _, p := range allB {
		raw, _ := os.ReadFile(p)
		s := string(raw)
		if strings.Contains(s, secretHex) || strings.Contains(s, "plaintext-secret") || strings.Contains(s, "/Users/pittcat/x") || strings.Contains(s, "PRIVATE WINDOW TITLE") {
			t.Fatalf("unredacted secret/title/path leaked in %s", p)
		}
	}
	if manifest["redactionCount"].(float64) == 0 {
		t.Fatal("redactionCount should be > 0")
	}
	// Size cap & honesty.
	if sz := res["bytes"].(int); sz > debugBundleMaxBytes+8192 {
		t.Fatalf("bundle size %d exceeds budget", sz)
	}
	if res["truncated"] != true || manifest["complete"] != false {
		t.Fatalf("oversized input must be trimmed and marked complete=false: truncated=%v complete=%v", res["truncated"], manifest["complete"])
	}
	// Retention checks.
	dirs, _ := os.ReadDir(diagRoot)
	runDirs := 0
	for _, d := range dirs {
		if strings.HasPrefix(d.Name(), "run-") {
			runDirs++
		}
		if d.Name() == "run-ancient" {
			t.Fatal("expired bundle directory was not cleaned up")
		}
	}
	if runDirs > debugKeepMax {
		t.Fatalf("too many retained run bundles: %d", runDirs)
	}
	if _, err := os.Stat(unrelated); err != nil {
		t.Fatal("cleanup removed unrelated directory versions/")
	}

	// Invalid arguments rejected.
	if _, err := mgr.DebugExport(context.Background(), DebugExportOpts{TraceID: "t", RunID: "run-x"}); err == nil {
		t.Fatal("both traceId and runId must be rejected")
	} else {
		ce := &protocol.CodedError{}
		if !errors.As(err, &ce) || ce.Code != "INVALID_ARGUMENT" {
			t.Fatalf("expected INVALID_ARGUMENT, got %v", err)
		}
	}
	if _, err := mgr.DebugExport(context.Background(), DebugExportOpts{RunID: "../evil"}); err == nil {
		t.Fatal("path traversal runId must be rejected")
	}
	if _, err := mgr.DebugExport(context.Background(), DebugExportOpts{RunID: "run-nonexistent"}); err == nil {
		t.Fatal("unknown runId must fail")
	}

	// Concurrent exports get isolated directories and all write valid manifests.
	var wg sync.WaitGroup
	errs := make(chan error, 6)
	seenDirs := map[string]bool{}
	var dmu sync.Mutex
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := mgr.DebugExport(context.Background(), DebugExportOpts{})
			if err != nil {
				errs <- err
				return
			}
			d := r["dir"].(string)
			if strings.HasPrefix(d, "~") {
				home, _ := os.UserHomeDir()
				d = home + strings.TrimPrefix(d, "~")
			}
			dmu.Lock()
			seenDirs[d] = true
			dmu.Unlock()
			if _, err := os.ReadFile(filepath.Join(d, "manifest.json")); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatal(e)
	}
	if len(seenDirs) != 6 {
		t.Fatalf("concurrent exports collided: %d distinct dirs", len(seenDirs))
	}
}
