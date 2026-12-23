package devcfg

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"hs2-pilot/internal/bridge"
	"hs2-pilot/internal/config"
)

func TestScenarioCatalogMatchesTypeScriptSource(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node unavailable")
	}
	tsPath, _ := filepath.Abs(filepath.Join("..", "..", "examples", "test-config", "src", "scenarios.ts"))
	js := `
const ts = require(` + mustJSON(filepath.Join(filepath.Dir(toolsDirForTest(t)), "node_modules", "typescript")) + `);
const fs = require('fs');
const code = ts.transpileModule(fs.readFileSync(` + mustJSON(tsPath) + `, 'utf8'), { compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2020 } }).outputText;
const mod = { exports: {} };
new Function('module', 'exports', code)(mod, mod.exports);
process.stdout.write(JSON.stringify(mod.exports.SCENARIO_NAMES));
`
	out, err := exec.Command(node, "-e", js).CombinedOutput()
	if err != nil {
		t.Fatalf("node scenario extraction failed: %v: %s", err, out)
	}
	var names []string
	if err := json.Unmarshal(out, &names); err != nil {
		t.Fatalf("parse scenario names %s: %v", out, err)
	}
	goNames := scenarioNames()
	if len(names) != len(goNames) {
		t.Fatalf("scenario count mismatch: TS %v vs Go %v", names, goNames)
	}
	for i := range names {
		if names[i] != goNames[i] {
			t.Fatalf("scenario order/name mismatch at %d: %s vs %s", i, names[i], goNames[i])
		}
	}
}

type fakeHelperHandle struct {
	pid     int
	onClose func()
	closed  bool
}

func (f *fakeHelperHandle) PID() int { return f.pid }
func (f *fakeHelperHandle) Close() error {
	if !f.closed {
		f.closed = true
		if f.onClose != nil {
			f.onClose()
		}
	}
	return nil
}

type hsSim struct {
	mu                 sync.Mutex
	testDir            string
	runtimeID          string
	buildID            string
	ready              bool
	stage              string
	rtSeq              int
	diagSeq            int
	bizSeq             int
	events             []map[string]any
	biz                []map[string]any
	resources          []map[string]any
	windows            []map[string]any
	focusedID          int
	nextHelper         int
	doubleFire         bool
	ipcDown            bool
	breakWinList       bool
	failFocusUnknown   bool
	breakWinAfterFocus bool
	catalog            []map[string]any
}

var embeddedBuildIDRe = regexp.MustCompile(`b-[0-9]{8}T[0-9]{6}-[0-9a-f]+`)

func (s *hsSim) reloadFromDisk() {
	s.rtSeq++
	s.runtimeID = "rt-sim-" + strconvItoa(s.rtSeq)
	s.diagSeq = 0
	s.bizSeq = 0
	s.events = []map[string]any{}
	s.biz = []map[string]any{}
	b, _ := os.ReadFile(filepath.Join(s.testDir, "bundle.js"))
	content := string(b)
	m := embeddedBuildIDRe.FindStringSubmatch(content)
	bid := "b-seed"
	if m != nil {
		bid = m[0]
	}
	if strings.Contains(content, "init-fail-marker-v1") {
		s.stage = "runtime_error"
		s.ready = false
		s.buildID = bid
		s.diagSeq++
		s.events = append(s.events, map[string]any{"seq": 1, "cursor": s.runtimeID + ":1", "ts": 100, "level": "error", "stage": "runtime_init", "message": "sim init fail", "buildId": bid, "stack": []any{}})
		s.resources = []map[string]any{}
		return
	}
	s.buildID = bid
	s.ready = true
	s.stage = "ready"
	s.resources = []map[string]any{{"id": "test-hotkey", "kind": "hotkey", "description": "test hotkey", "triggerCount": 0, "active": true, "registeredAt": 100}}
}

func (s *hsSim) nextRuntimeCatalog() {
	s.catalog = nil
	for _, name := range scenarioNames() {
		s.catalog = append(s.catalog, map[string]any{"name": name})
	}
}

func (s *hsSim) pushBiz(typ, name, source string, data map[string]any) {
	s.bizSeq++
	s.biz = append(s.biz, map[string]any{
		"seq": s.bizSeq, "cursor": s.runtimeID + ":" + strconvItoa(s.bizSeq), "ts": 1000 + s.bizSeq,
		"type": typ, "name": name, "source": source, "data": data,
	})
}

func (s *hsSim) caller() Caller {
	return &recordingCaller{fn: func(op string, args map[string]any) any {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.ipcDown && op != "config.reload" {
			return errors.New("simulated IPC unreachable")
		}
		switch op {
		case "dev.status":
			bid := s.buildID
			// Deep-ish copy via JSON for isolation.
			st := map[string]any{
				"runtimeId": s.runtimeID, "buildId": &bid, "ready": s.ready, "stage": s.stage,
				"events": s.events, "bizEvents": s.biz, "resources": s.resources, "scenarioCatalog": s.catalog, "dropped": 0, "bizDropped": 0,
			}
			return map[string]any{"status": st}
		case "config.reload":
			s.reloadFromDisk()
			return map[string]any{"scheduled": true}
		case "health":
			return map[string]any{"accessibility": true, "ipcListening": true, "focusedWindowId": s.focusedID}
		case "window.list":
			if s.breakWinList {
				return errors.New("simulated window.list failure")
			}
			return windowsCopy(s.windows)
		case "window.focused":
			for _, w := range s.windows {
				if toInt(w["id"], 0) == s.focusedID {
					return map[string]any{"focused": true, "window": windowsCopy([]map[string]any{w})[0]}
				}
			}
			return map[string]any{"focused": false, "window": nil}
		case "window.focus":
			if s.failFocusUnknown {
				if s.breakWinAfterFocus {
					s.breakWinList = true
				}
				return &bridge.CallError{Code: "TIMEOUT", OutcomeUnknown: true, Message: "simulated write timeout"}
			}
			id := toInt(args["id"], 0)
			for _, w := range s.windows {
				if toInt(w["id"], 0) == id {
					s.focusedID = id
					return map[string]any{"id": id, "accepted": true}
				}
			}
			return &bridge.CallError{Code: "WINDOW_NOT_FOUND", Message: "not found"}
		case "windows.applyFrames":
			moves, _ := args["moves"].([]map[string]any)
			if moves == nil {
				// args came via map literal []map[string]any (not JSON) in Go tests.
				if raw, ok := args["moves"].([]map[string]any); ok {
					moves = raw
				} else {
					_ = json.Unmarshal(mustJSONBytes(args["moves"]), &moves)
				}
			}
			for _, mv := range moves {
				id := toInt(mv["id"], 0)
				for _, w := range s.windows {
					if toInt(w["id"], 0) == id {
						w["frame"] = mv["target"]
					}
				}
			}
			return map[string]any{"results": []any{}, "focusedId": s.focusedID}
		case "dev.scenario":
			action := asString(args["action"])
			pm := asMap(args["params"])
			if action == "discover" {
				return map[string]any{"ok": true, "hasTestTrigger": true, "catalog": s.catalog}
			}
			if action == "preflight" {
				return map[string]any{"ok": true, "ready": s.ready}
			}
			if action == "act" {
				sub := asString(pm["subAction"])
				switch sub {
				case "hotkey-direct":
					s.hotkeyTrigger("direct")
					return map[string]any{"ok": true, "source": "direct"}
				case "hotkey-physical":
					s.hotkeyTrigger("physical")
					return map[string]any{"ok": true, "source": "physical"}
				case "close-test-window":
					wid := toInt(pm["windowId"], 0)
					var kept []map[string]any
					closed := false
					for _, w := range s.windows {
						if toInt(w["id"], 0) == wid {
							closed = true
							continue
						}
						kept = append(kept, w)
					}
					s.windows = kept
					if s.focusedID == wid {
						s.focusedID = 0
						if len(kept) > 0 {
							s.focusedID = toInt(kept[0]["id"], 0)
						}
					}
					return map[string]any{"ok": closed, "closed": closed, "id": wid}
				}
			}
			return map[string]any{"ok": true}
		}
		return map[string]any{}
	}}
}

func mustJSONBytes(v any) []byte { b, _ := json.Marshal(v); return b }

func windowsCopy(in []map[string]any) []any {
	b, _ := json.Marshal(in)
	var out []any
	_ = json.Unmarshal(b, &out)
	return out
}

func (s *hsSim) hotkeyTrigger(source string) {
	s.pushBiz("hotkey", "test-hotkey", source, map[string]any{"source": source})
	if s.doubleFire {
		s.pushBiz("hotkey", "test-hotkey", source, map[string]any{"source": source})
	}
	for _, r := range s.resources {
		if r["id"] == "test-hotkey" {
			r["triggerCount"] = toInt(r["triggerCount"], 0) + 1
			if s.doubleFire {
				r["triggerCount"] = toInt(r["triggerCount"], 0) + 1
			}
		}
	}
}

func setupSimulatedManager(t *testing.T) (*Manager, *hsSim, string) {
	t.Helper()
	root := t.TempDir()
	proj := filepath.Join(root, "project")
	testDir := filepath.Join(root, "testcfg")
	os.MkdirAll(filepath.Join(proj, "src"), 0700)
	os.MkdirAll(testDir, 0700)
	// Copy real bundle.ts + sdk.ts + scenarios.ts so real Builder compiles them.
	srcDir, _ := filepath.Abs(filepath.Join("..", "..", "examples", "test-config", "src"))
	for _, f := range []string{"bundle.ts", "sdk.ts", "scenarios.ts"} {
		b, err := os.ReadFile(filepath.Join(srcDir, f))
		if err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(proj, "src", f), b, 0600)
	}
	cfg := config.Config{
		DevEnabled: true, LayoutEnabled: true, DevProjectDir: proj, DevTestConfigDir: testDir,
		DevCandidatePath: filepath.Join(proj, "dist", "bundle.js"), DevEntry: DefaultDevEntry,
		DevToolsDir: toolsDirForTest(t),
	}
	sim := &hsSim{testDir: testDir, windows: []map[string]any{
		{"id": 100, "pid": 900, "frame": map[string]any{"x": 10, "y": 10, "w": 800, "h": 600}, "screen": map[string]any{"uuid": "scr-1", "frame": map[string]any{"x": 0, "y": 0, "w": 1920, "h": 1080}}, "isStandard": true},
	}, focusedID: 100}
	sim.nextRuntimeCatalog()
	m := &Manager{Cfg: cfg, Caller: sim.caller(), Dir: root}
	// Build initial candidate and load into simulated runtime directly (like initial setup load).
	b := &Builder{Cfg: cfg}
	if _, err := b.Build(context.Background(), ""); err != nil {
		t.Fatalf("initial build failed: %v", err)
	}
	data, _ := os.ReadFile(cfg.DevCandidatePath)
	os.WriteFile(filepath.Join(testDir, "bundle.js"), data, 0600)
	sim.reloadFromDisk()
	sim.runtimeID = "rt-sim-initial" // deterministic baseline runtime ID
	return m, sim, root
}

func addFakeHelperHook(m *Manager, sim *hsSim, nextWindowID *int) {
	_ = nextWindowID
	idCounter := 200
	m.Hooks = &TestHooks{
		StartHelper: func(ctx context.Context, helperPath string) (TestHelperHandle, error) {
			sim.mu.Lock()
			defer sim.mu.Unlock()
			sim.nextHelper++
			pid := 50000 + sim.nextHelper
			firstNewID := 0
			for i := 0; i < 2; i++ {
				idCounter++
				id := idCounter
				if i == 0 {
					firstNewID = id
				}
				w := map[string]any{
					"id": id, "pid": pid,
					"frame":      map[string]any{"x": 200 + i*300, "y": 200 + i*40, "w": 600, "h": 450},
					"screen":     map[string]any{"uuid": "scr-1", "frame": map[string]any{"x": 0, "y": 0, "w": 1920, "h": 1080}},
					"isStandard": true,
				}
				sim.windows = append(sim.windows, w)
			}
			sim.focusedID = firstNewID
			return &fakeHelperHandle{pid: pid, onClose: func() {
				sim.mu.Lock()
				defer sim.mu.Unlock()
				var kept []map[string]any
				for _, w := range sim.windows {
					if toInt(w["pid"], 0) != pid {
						kept = append(kept, w)
					}
				}
				sim.windows = kept
				sim.focusedID = 100
			}}, nil
		},
	}
}

func containsWin(wins []map[string]any, id int) bool {
	for _, w := range wins {
		if toInt(w["id"], 0) == id {
			return true
		}
	}
	return false
}

func TestAllTenFixedScenariosPassAgainstSimulatedHS2(t *testing.T) {
	m, sim, stateDir := setupSimulatedManager(t)
	nextID := 300
	addFakeHelperHook(m, sim, &nextID)
	optsBase := TestOpts{Suite: "integration", Repeat: 1, Scopes: []string{"inspect", "dev", "layout"}, PollInterval: 10 * time.Millisecond}
	stopTrue := true
	optsBase.StopOnFailure = &stopTrue

	// Focus initial user window after scenarios to keep focus deterministic.
	sim.focusedID = 100
	scenariosToRun := []string{
		"build-error-no-deploy", "init-error-recovery", "hotkey-single-fire", "reload-no-duplicate-resources",
		"app-focus", "window-split", "layout-restore", "target-window-closed", "version-rollback", "unknown-write-readback",
	}
	for _, name := range scenariosToRun {
		t.Run(name, func(t *testing.T) {
			o := optsBase
			o.Scenario = name
			rep, err := m.Test(context.Background(), o)
			if err != nil {
				t.Fatalf("Test(%s) error: %v", name, err)
			}
			if rep["verdict"] != "pass" {
				b, _ := json.Marshal(rep["results"])
				t.Fatalf("scenario %s verdict=%v reason=%s results=%s", name, rep["verdict"], rep["reason"], string(b[:minInt(len(b), 3000)]))
			}
			if rep["debugBundle"] != "diagnostics/"+asString(rep["runId"]) {
				t.Fatalf("debugBundle link mismatch: %+v", rep["debugBundle"])
			}
			runDir := filepath.Join(stateDir, "diagnostics", asString(rep["runId"]))
			tb, rerr := os.ReadFile(filepath.Join(runDir, "test-result.json"))
			if rerr != nil {
				t.Fatalf("debug bundle missing test-result.json: %v", rerr)
			}
			if !strings.Contains(string(tb), asString(rep["runId"])) {
				t.Fatal("test-result.json runId mismatch")
			}
			// Verify lifecycle stages recorded in each attempt.
			atts := rep["results"].([]AttemptResult)
			for _, a := range atts {
				if !a.Restore.Passed {
					t.Fatalf("restore failed in pass report: %+v", a.Restore)
				}
			}
			// Window helper processes must not leave windows behind.
			for _, w := range sim.windows {
				if toInt(w["pid"], 0) >= 50000 && toInt(w["pid"], 0) < 60000 {
					t.Fatalf("helper windows leaked after scenario: %v", sim.windows)
				}
			}
		})
	}
	// physical triggerSource for hotkey-single-fire also passes with source=physical.
	o := optsBase
	o.Scenario = "hotkey-single-fire"
	o.TriggerSource = "physical"
	rep, err := m.Test(context.Background(), o)
	if err != nil || rep["verdict"] != "pass" {
		t.Fatalf("physical hotkey-single-fire failed: %v %+v", err, rep)
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func TestScenarioFaultInjectionAndVerdictEdges(t *testing.T) {
	m, sim, _ := setupSimulatedManager(t)
	baseOpts := TestOpts{Suite: "integration", Scenario: "hotkey-single-fire", Scopes: []string{"dev"}, PollInterval: 10 * time.Millisecond}

	// Double fire -> eventCount assertion fails -> verdict fail and CLI would exit non-zero.
	sim.doubleFire = true
	rep, err := m.Test(context.Background(), baseOpts)
	if err != nil || rep["verdict"] != "fail" || rep["failed"].(int) != 1 {
		t.Fatalf("expected fail on double event: %v %+v", err, rep["verdict"])
	}
	sim.doubleFire = false

	// Custom runner tests: clear bundle scenario catalog gate for ad-hoc test scenarios.
	sim.catalog = nil
	m.Hooks = &TestHooks{}
	// Inject outcomeUnknown directly by testing runner with custom scenario.
	m2 := m
	orig := scenarioSpecs["custom-outcome-test"]
	_ = orig
	defer delete(scenarioSpecs, "custom-outcome-test")
	scenarioSpecs["custom-outcome-test"] = scenarioSpec{
		Name: "custom-outcome-test", Timeout: 5 * time.Second, RequiredScopes: []string{"dev"},
		Run: func(e *scenarioEnv) scenarioOutcome {
			e.stage("arrange")
			e.stage("act")
			e.outcomeUnknown = true // bridge reported unknown write outcome
			e.stage("wait/readback")
			e.stage("assert")
			return scenarioOutcome{Assertions: []AssertionResult{{Type: "unchangedState", Passed: true}}, Reason: "write outcome unknown"}
		},
	}
	r, err := m2.Test(context.Background(), TestOpts{Suite: "integration", Scenario: "custom-outcome-test", Scopes: []string{"dev"}})
	if err != nil || r["verdict"] != "inconclusive" || r["inconclusive"].(int) != 1 {
		t.Fatalf("outcomeUnknown write must yield inconclusive: %v %v", r["verdict"], err)
	}

	// Scope missing on window-split -> blocked without running arrange/act.
	rScope, err := m.Test(context.Background(), TestOpts{Suite: "integration", Scenario: "window-split", Scopes: []string{"dev", "inspect"}})
	if err != nil || rScope["verdict"] != "blocked" || len(rScope["missingEvidence"].([]string)) == 0 {
		t.Fatalf("missing layout scope must yield blocked with missing conditions: %v %v", rScope["verdict"], rScope["missingEvidence"])
	}

	// Preflight IPC down -> blocked and scenario never executes body.
	mSim2 := sim
	mSim2.mu.Lock()
	mSim2.ipcDown = true
	mSim2.mu.Unlock()
	bodyRan := false
	scenarioSpecs["custom-pre-test"] = scenarioSpec{
		Name: "custom-pre-test", Timeout: 5 * time.Second, RequiredScopes: []string{"dev"},
		Run: func(e *scenarioEnv) scenarioOutcome { bodyRan = true; return scenarioOutcome{} },
	}
	defer delete(scenarioSpecs, "custom-pre-test")
	rPre, err := m.Test(context.Background(), TestOpts{Suite: "integration", Scenario: "custom-pre-test", Scopes: []string{"dev"}})
	if err != nil || rPre["verdict"] != "blocked" || bodyRan {
		t.Fatalf("IPC down preflight must block without running body: %v ran=%v err=%v", rPre["verdict"], bodyRan, err)
	}
	mSim2.mu.Lock()
	mSim2.ipcDown = false
	mSim2.mu.Unlock()
}

func TestRunnerCancellationTimeoutRestoreFailureAndPanic(t *testing.T) {
	m, _, _ := setupSimulatedManager(t)
	// Use minimal custom runner tests; scenarios don't need reload catalog check (sim catalog non-empty only checks scenario in list).
	// Provide catalog match by temporarily setting catalog via status? scenarioEnv runner checks st.ScenarioCatalog only if len>0 -> register names in sim catalog.
	mCaller := m.Caller
	_ = mCaller
	// Build a bare manager without scenarioCatalog filter.
	sim := &hsSim{testDir: t.TempDir(), runtimeID: "rt-r", buildID: "b-r", ready: true, stage: "ready", catalog: nil}
	sim.windows = []map[string]any{{"id": 1, "pid": 10, "frame": map[string]any{"x": 0, "y": 0, "w": 100, "h": 100}, "screen": map[string]any{"uuid": "s"}, "isStandard": true}}
	m.Caller = sim.caller()

	defer func() {
		for _, n := range []string{"t-pass", "t-flaky", "t-cancel", "t-timeout", "t-restorefail", "t-panic"} {
			delete(scenarioSpecs, n)
		}
	}()

	mkRun := func(runFn func(e *scenarioEnv) scenarioOutcome) scenarioSpec {
		return scenarioSpec{Name: "t", Timeout: 5 * time.Second, RequiredScopes: []string{"dev"}, Run: func(e *scenarioEnv) scenarioOutcome {
			e.stage("arrange")
			e.stage("act")
			out := runFn(e)
			e.stage("wait/readback")
			e.stage("assert")
			return out
		}}
	}

	// 1. stopOnFailure true vs false with flaky attempt 1 failure and subsequent passes.
	scenarioSpecs["t-flaky"] = mkRun(func(e *scenarioEnv) scenarioOutcome {
		e.RestoreOrderTrack()
		fail := e.attempt == 1
		return scenarioOutcome{Assertions: []AssertionResult{{Type: "eventCount", Passed: !fail, Expected: 1, Actual: map[bool]int{true: 1, false: 0}[fail]}}, RestoreFn: func(ctx context.Context) RestoreResult {
			return RestoreResult{Passed: true, Details: []string{"restored attempt " + jsonInt(e.attempt)}}
		}}
	})
	stopTrue := true
	r1, _ := m.Test(context.Background(), TestOpts{Suite: "integration", Scenario: "t-flaky", Repeat: 3, StopOnFailure: &stopTrue, Scopes: []string{"dev"}})
	if r1["verdict"] != "fail" || r1["attempts"].(int) != 1 {
		t.Fatalf("stopOnFailure=true should stop after 1 fail: %+v", r1)
	}
	stopFalse := false
	r2, _ := m.Test(context.Background(), TestOpts{Suite: "integration", Scenario: "t-flaky", Repeat: 3, StopOnFailure: &stopFalse, Scopes: []string{"dev"}})
	if r2["verdict"] != "fail" || r2["attempts"].(int) != 3 || r2["passed"].(int) != 2 || r2["failed"].(int) != 1 {
		t.Fatalf("stopOnFailure=false must report all 3 attempts and overall fail: %+v", r2)
	}

	// 2. Cancellation mid-act -> restore still runs and verdict inconclusive (no deterministic assertion fail).
	calledRestore := false
	scenarioSpecs["t-cancel"] = mkRun(func(e *scenarioEnv) scenarioOutcome {
		// Trigger cancel via context cancel function stored below.
		cancelFn()
		return scenarioOutcome{Assertions: []AssertionResult{{Type: "eventCount", Passed: true}}, RestoreFn: func(ctx context.Context) RestoreResult {
			calledRestore = true
			if ctx.Err() != nil {
				return RestoreResult{Passed: false, Details: []string{"restore context already canceled"}}
			}
			return RestoreResult{Passed: true, Details: []string{"cleaned up after cancel with fresh context"}}
		}}
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancelFn = cancel
	rC, _ := m.Test(ctx, TestOpts{Suite: "integration", Scenario: "t-cancel", Scopes: []string{"dev"}})
	if rC["verdict"] != "inconclusive" || !calledRestore {
		t.Fatalf("cancellation must yield inconclusive and run restore: %v calledRestore=%v", rC["verdict"], calledRestore)
	}

	// 3. Per-scenario hard timeout -> restore still runs on fresh context and verdict inconclusive.
	restoredAfterTimeout := false
	scenarioSpecs["t-timeout"] = mkRun(func(e *scenarioEnv) scenarioOutcome {
		time.Sleep(80 * time.Millisecond)
		return scenarioOutcome{Assertions: []AssertionResult{{Type: "eventCount", Passed: true}}, RestoreFn: func(ctx context.Context) RestoreResult {
			restoredAfterTimeout = ctx.Err() == nil
			return RestoreResult{Passed: ctx.Err() == nil}
		}}
	})
	rT, _ := m.Test(context.Background(), TestOpts{Suite: "integration", Scenario: "t-timeout", ScenarioTimeout: 30 * time.Millisecond, Scopes: []string{"dev"}})
	if rT["verdict"] != "inconclusive" || !restoredAfterTimeout {
		t.Fatalf("hard timeout must yield inconclusive and non-expired restore: %v restored=%v", rT["verdict"], restoredAfterTimeout)
	}

	// 4. Restore failure fails whole round even when business assertions pass.
	scenarioSpecs["t-restorefail"] = mkRun(func(e *scenarioEnv) scenarioOutcome {
		return scenarioOutcome{Assertions: []AssertionResult{{Type: "eventCount", Passed: true}}, RestoreFn: func(ctx context.Context) RestoreResult {
			return RestoreResult{Passed: false, Details: []string{"window frame stuck"}}
		}}
	})
	rRF, _ := m.Test(context.Background(), TestOpts{Suite: "integration", Scenario: "t-restorefail", Scopes: []string{"dev"}})
	if rRF["verdict"] != "fail" || rRF["failed"].(int) != 1 {
		t.Fatalf("restore failure must fail round: %v", rRF["verdict"])
	}

	// 5. Panic inside scenario recovered and scene restored.
	scenarioSpecs["t-panic"] = mkRun(func(e *scenarioEnv) scenarioOutcome {
		panic("injected panic in test scenario")
	})
	rP, err := m.Test(context.Background(), TestOpts{Suite: "integration", Scenario: "t-panic", Scopes: []string{"dev"}})
	if err != nil || rP["verdict"] != "fail" {
		t.Fatalf("panic must be contained and reported fail, got %v %v", rP["verdict"], err)
	}
}

var cancelFn func()

func (e *scenarioEnv) RestoreOrderTrack() {}

func TestUnknownWriteReadbackScenarioBranches(t *testing.T) {
	m, sim, _ := setupSimulatedManager(t)
	// Readback succeeds + write unknown -> scenario passes because idempotent readback proves unchanged state and exactly 1 logical write.
	sim.failFocusUnknown = true
	rep, err := m.Test(context.Background(), TestOpts{Suite: "integration", Scenario: "unknown-write-readback", Scopes: []string{"inspect", "dev"}})
	if err != nil || rep["verdict"] != "pass" {
		t.Fatalf("unknown write with successful unchanged readback should pass discipline check: %v %v", err, rep)
	}
	// Simulate readback unavailable after unknown write -> inconclusive.
	sim.breakWinList = true
	rep2, err := m.Test(context.Background(), TestOpts{Suite: "integration", Scenario: "unknown-write-readback", Scopes: []string{"inspect", "dev"}})
	// breakWinList breaks preflight window.list too -> preflight blocked! Preflight runs before write so no write occurs -> blocked is expected.
	if err != nil || (rep2["verdict"] != "inconclusive" && rep2["verdict"] != "blocked") {
		t.Fatalf("readback unavailable must yield non-pass inconclusive/blocked, got %v", rep2["verdict"])
	}
	sim.breakWinList = false

	// Break window.list ONLY AFTER focus write (preflight passes) -> readback unavailable -> inconclusive.
	sim.breakWinList = false
	sim.failFocusUnknown = true
	sim.breakWinAfterFocus = true
	rep3, err := m.Test(context.Background(), TestOpts{Suite: "integration", Scenario: "unknown-write-readback", Scopes: []string{"inspect", "dev"}, ScenarioTimeout: 600 * time.Millisecond, PollInterval: 10 * time.Millisecond})
	if err != nil || rep3["verdict"] != "inconclusive" {
		t.Fatalf("write outcome unknown + failed readback must yield inconclusive: verdict=%v err=%v", rep3["verdict"], err)
	}
}

func TestUnitSuiteNeverTouchesRealHS2AndSummariesPersisted(t *testing.T) {
	m, _, stateDir := setupSimulatedManager(t)
	callerCalls := 0
	innerCaller := m.Caller
	m.Caller = &recordingCaller{fn: func(op string, args map[string]any) any {
		callerCalls++
		v, err := innerCaller.Call(context.Background(), op, args)
		if err != nil {
			return err
		}
		return v
	}}
	projTest := filepath.Join(m.Cfg.DevProjectDir, "test")
	os.MkdirAll(projTest, 0700)

	// 1. Missing test files -> blocked, zero HS2 calls.
	repBlocked, err := m.Test(context.Background(), TestOpts{Suite: "unit", Scopes: []string{"dev"}})
	if err != nil || repBlocked["verdict"] != "blocked" || callerCalls != 0 {
		t.Fatalf("empty unit dir should block without touching HS2: %v calls=%d", repBlocked["verdict"], callerCalls)
	}

	// 2. Passing test file -> pass with per-test TAP assertions and zero HS2 calls.
	os.WriteFile(filepath.Join(projTest, "a.test.mjs"), []byte("import test from 'node:test';\nimport assert from 'node:assert/strict';\ntest('one', () => assert.equal(1+1, 2));\n"), 0600)
	repPass, err := m.Test(context.Background(), TestOpts{Suite: "unit", Scopes: []string{"dev"}})
	if err != nil || repPass["verdict"] != "pass" || callerCalls != 0 || repPass["layer"] != "unit" {
		t.Fatalf("passing unit suite wrong: %v verdict=%v calls=%d", err, repPass["verdict"], callerCalls)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "test-runs", asString(repPass["runId"])+".json")); err != nil {
		t.Fatal("unit run summary not persisted to test-runs/")
	}

	// 3. Failing test file -> fail verdict.
	os.WriteFile(filepath.Join(projTest, "b.test.mjs"), []byte("import test from 'node:test';\nimport assert from 'node:assert/strict';\ntest('bad', () => assert.equal(1, 2));\n"), 0600)
	repFail, err := m.Test(context.Background(), TestOpts{Suite: "unit", Scopes: []string{"dev"}})
	if err != nil || repFail["verdict"] != "fail" || repFail["ok"] != false || callerCalls != 0 {
		t.Fatalf("failing unit suite must report fail and exit non-zero caller: %v verdict=%v", err, repFail["verdict"])
	}
}
