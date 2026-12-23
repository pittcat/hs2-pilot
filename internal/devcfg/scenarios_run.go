package devcfg

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"hs2-pilot/internal/bridge"
	"hs2-pilot/internal/config"
	"hs2-pilot/internal/protocol"
)

func (m *Manager) candidatePathResolved() string {
	if m.Cfg.DevCandidatePath != "" {
		return m.Cfg.DevCandidatePath
	}
	return filepath.Join(m.Cfg.DevProjectDir, "dist", "bundle.js")
}

func (m *Manager) activePaths() (string, string) {
	return filepath.Join(m.Cfg.DevTestConfigDir, "bundle.js"), filepath.Join(m.Cfg.DevTestConfigDir, "bundle.js.map")
}

type bundlePairBackup struct {
	jsBytes  []byte
	hasJS    bool
	mapBytes []byte
	hasMap   bool
}

func (e *scenarioEnv) saveActiveBackup() bundlePairBackup {
	active, _ := e.m.activePaths()
	b := bundlePairBackup{}
	if data, err := os.ReadFile(active); err == nil {
		b.jsBytes = data
		b.hasJS = true
	}
	if data, err := os.ReadFile(active + ".map"); err == nil {
		b.mapBytes = data
		b.hasMap = true
	}
	return b
}

func (e *scenarioEnv) restoreActiveAndReload(ctx context.Context, backup bundlePairBackup, expectedBuildID string) RestoreResult {
	res := RestoreResult{Passed: true, Details: []string{}}
	active, _ := e.m.activePaths()
	if backup.hasJS {
		if err := config.AtomicWrite(active, backup.jsBytes, 0600); err != nil {
			res.Passed = false
			res.Details = append(res.Details, "failed to write active bundle backup: "+err.Error())
			return res
		}
	}
	if backup.hasMap {
		_ = config.AtomicWrite(active+".map", backup.mapBytes, 0600)
	} else {
		_ = os.Remove(active + ".map")
	}
	_, _ = e.m.Caller.Call(ctx, "config.reload", map[string]any{})
	baseBuild := expectedBuildID
	ok := Eventually(ctx, 12*time.Second, e.pollInterval(), func() (AssertionResult, bool) {
		st, err := e.m.fetchStatus(ctx)
		good := err == nil && st != nil && st.Ready && (baseBuild == "" || (st.BuildID != nil && *st.BuildID == baseBuild))
		if good {
			_, werr := e.m.Caller.Call(ctx, "window.list", map[string]any{"includeTitle": false})
			if werr != nil {
				good = false
			}
		}
		bid := ""
		if st != nil && st.BuildID != nil {
			bid = *st.BuildID
		}
		return AssertionResult{Type: "versionLoaded", Passed: good, Expected: baseBuild, Actual: bid}, good
	})
	if !ok.Passed {
		res.Passed = false
		res.Details = append(res.Details, "active bundle restore reload did not verify expected buildId/ready/window query")
	} else {
		res.Details = append(res.Details, "restored pre-scenario active bundle and verified buildId/ready/window query")
	}
	return res
}

func (e *scenarioEnv) writeProjectFile(relPath, content string) (string, error) {
	abs := filepath.Join(e.m.Cfg.DevProjectDir, filepath.FromSlash(relPath))
	// Backup pre-existing file if any, restore on cleanup; otherwise remove on cleanup.
	var prev []byte
	existed := false
	if b, err := os.ReadFile(abs); err == nil {
		prev = b
		existed = true
	}
	if err := config.AtomicWrite(abs, []byte(content), 0600); err != nil {
		return "", err
	}
	e.cleanupFns = append(e.cleanupFns, func(ctx context.Context) error {
		if existed {
			return config.AtomicWrite(abs, prev, 0600)
		}
		if err := os.Remove(abs); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	})
	return relPath, nil
}

func (e *scenarioEnv) candidatePairRestore() func(ctx context.Context) RestoreResult {
	cand := e.m.candidatePathResolved()
	js, jerr := os.ReadFile(cand)
	mb, merr := os.ReadFile(cand + ".map")
	return func(ctx context.Context) RestoreResult {
		res := RestoreResult{Passed: true, Details: []string{}}
		if jerr == nil {
			if err := config.AtomicWrite(cand, js, 0600); err != nil {
				res.Passed = false
				res.Details = append(res.Details, "candidate restore write failed: "+err.Error())
				return res
			}
		}
		if merr == nil {
			_ = config.AtomicWrite(cand+".map", mb, 0600)
		}
		res.Details = append(res.Details, "restored original candidate bundle file and source map")
		return res
	}
}

// 1. build-error-no-deploy
func runBuildErrorNoDeploy(e *scenarioEnv) scenarioOutcome {
	e.stage("arrange")
	candPath := e.m.candidatePathResolved()
	candBefore, _ := os.ReadFile(candPath)
	candHashBefore := sha256Hex(candBefore)
	restoreCand := e.candidatePairRestore()
	entryRel, werr := e.writeProjectFile("src/__hs2p_scenario_broken.ts", "const __wrong: number = 'not-a-number';\nexport const wrongVal = __wrong;\n")
	if werr != nil {
		return scenarioOutcome{VerdictHint: VerdictFail, Reason: "failed to write fixed TS error fixture: " + werr.Error()}
	}
	e.baseBuildID = ""
	if st, err := e.m.fetchStatus(e.ctx); err == nil && st != nil {
		if st.BuildID != nil {
			e.baseBuildID = *st.BuildID
		}
		e.baseRuntimeID = st.RuntimeID
	}
	e.stage("act")
	_, berr := e.m.Build(e.ctx, entryRel)
	code := ""
	diagCount := 0
	var diags any
	if berr == nil {
		code = "NO_ERROR"
	} else {
		ce := &protocol.CodedError{}
		if errors.As(berr, &ce) {
			code = ce.Code
			if arr, ok := ce.Data["diagnostics"].([]any); ok {
				diagCount = len(arr)
			}
			diags = ce.Data["diagnostics"]
		} else {
			code = "UNKNOWN_ERROR"
		}
	}
	e.stage("wait/readback")
	candAfter, _ := os.ReadFile(candPath)
	candHashAfter := sha256Hex(candAfter)
	e.stage("assert")
	asserts := []AssertionResult{
		AssertApplicationState(
			map[string]any{"code": code, "diagnosticsPresent": diagCount > 0, "candidateUnchanged": candHashBefore == candHashAfter},
			map[string]any{"code": "CONFIG_BUILD_FAILED", "diagnosticsPresent": true, "candidateUnchanged": true},
		),
	}
	afterBuild := ""
	afterRT := ""
	if st, err := e.m.fetchStatus(e.ctx); err == nil && st != nil {
		if st.BuildID != nil {
			afterBuild = *st.BuildID
		}
		afterRT = st.RuntimeID
	}
	asserts = append(asserts, AssertUnchangedState(
		map[string]any{"buildId": e.baseBuildID, "runtimeId": e.baseRuntimeID},
		map[string]any{"buildId": afterBuild, "runtimeId": afterRT}, nil,
	))
	return scenarioOutcome{
		Assertions: asserts, RestoreFn: restoreCand,
		StateReadback:  map[string]any{"buildCode": code, "diagnosticsCount": diagCount, "candidateUnchanged": candHashBefore == candHashAfter, "deployCalls": e.writeCalls, "runtime": map[string]any{"buildId": afterBuild, "runtimeId": afterRT, "ready": afterBuild != ""}},
		AssertionNotes: map[string]any{"buildDiagnostics": diags},
	}
}

// 2. init-error-recovery
func runInitErrorRecovery(e *scenarioEnv) scenarioOutcome {
	e.stage("arrange")
	restoreCand := e.candidatePairRestore()
	entryRel, werr := e.writeProjectFile("src/__hs2p_scenario_initfail.ts", "export { BUILD_ID } from './bundle';\nimport { startWith } from './bundle';\nexport const __SCENARIO_INIT_FAIL__ = 'init-fail-marker-v1';\nexport function start(opts: { buildId?: string } = {}) { return startWith('runtime-fail', opts); }\n")
	if werr != nil {
		return scenarioOutcome{VerdictHint: VerdictFail, Reason: werr.Error()}
	}
	built, berr := e.m.Build(e.ctx, entryRel)
	if berr != nil {
		return scenarioOutcome{VerdictHint: VerdictFail, Reason: "init-failure fixture did not compile", Assertions: []AssertionResult{{Type: "applicationState", Passed: false, Expected: "fixture builds", Actual: redact(berr.Error())}}, RestoreFn: restoreCand}
	}
	failBuildID := asString(built["buildId"])
	baseBuild := e.baseBuildID
	e.stage("act")
	_, relErr := e.m.Reload(e.ctx, failBuildID)
	code := "NO_ERROR"
	prevRestored := false
	rbVerified := false
	if relErr != nil {
		ce := &protocol.CodedError{}
		if errors.As(relErr, &ce) {
			code = ce.Code
			prevRestored, _ = ce.Data["previousRestoredFromDisk"].(bool)
			rbVerified, _ = ce.Data["rollbackReloadVerified"].(bool)
		}
	}
	e.stage("wait/readback")
	Eventually(e.ctx, 6*time.Second, e.pollInterval(), func() (AssertionResult, bool) {
		st, err := e.m.fetchStatus(e.ctx)
		good := err == nil && st != nil && st.Ready && st.BuildID != nil && *st.BuildID == baseBuild
		return AssertionResult{Type: "versionLoaded", Passed: good}, good
	})
	stAfter, _ := e.m.fetchStatus(e.ctx)
	e.stage("assert")
	asserts := []AssertionResult{
		AssertApplicationState(
			map[string]any{"code": code, "previousRestoredFromDisk": prevRestored, "rollbackReloadVerified": rbVerified},
			map[string]any{"code": "RUNTIME_INIT_FAILED", "previousRestoredFromDisk": true, "rollbackReloadVerified": true},
		),
	}
	if stAfter != nil {
		asserts = append(asserts, AssertVersionLoaded(e.statusMap(stAfter), baseBuild, "", ""))
	}
	return scenarioOutcome{
		Assertions: asserts, RestoreFn: restoreCand,
		StateReadback: map[string]any{"failedBuildId": failBuildID, "reloadedCode": code, "previousRestoredFromDisk": prevRestored, "rollbackReloadVerified": rbVerified, "runtime": e.statusMap(stAfter)},
	}
}

// 3. hotkey-single-fire
func runHotkeySingleFire(e *scenarioEnv) scenarioOutcome {
	e.stage("arrange")
	inv, ierr := e.m.Inventory(e.ctx)
	if ierr != nil || inv["available"] != true {
		return scenarioOutcome{VerdictHint: VerdictBlocked, Missing: []string{"runtime inventory available"}, Reason: "inventory unavailable"}
	}
	counts := asIntMap(inv["counts"])
	if counts["hotkey"] < 1 {
		return scenarioOutcome{VerdictHint: VerdictBlocked, Missing: []string{"at least one active SDK-registered hotkey resource"}, Reason: "no hotkey in inventory"}
	}
	beforeTC := 0
	if res, ok := inv["resources"].([]map[string]any); ok {
		for _, r := range res {
			if asString(r["id"]) == "test-hotkey" {
				beforeTC = toInt(r["triggerCount"], 0)
				break
			}
		}
	}
	subAction := "hotkey-direct"
	if e.opts.TriggerSource == "physical" {
		subAction = "hotkey-physical"
	}
	e.stage("act")
	actRes, actErr := e.callScenarioBridge(e.ctx, "act", map[string]any{"subAction": subAction})
	if actErr != nil && !e.outcomeUnknown {
		return scenarioOutcome{
			Assertions: []AssertionResult{{Type: "applicationState", Passed: false, Expected: "trigger accepted", Actual: redact(actErr.Error())}},
			Reason:     "test hotkey trigger call failed before readback",
		}
	}
	e.stage("wait/readback")
	Eventually(e.ctx, 5*time.Second, e.pollInterval(), func() (AssertionResult, bool) {
		post, err := e.fetchPost()
		if err != nil {
			return AssertionResult{Type: "eventCount", Passed: false, Actual: -1}, false
		}
		n := countBizType(post.biz, "hotkey")
		return AssertionResult{Type: "eventCount", Passed: n >= 1, Expected: 1, Actual: n}, n >= 1
	})
	// Bounded settle window then final readback to catch duplicate deliveries.
	select {
	case <-e.ctx.Done():
	case <-time.After(minDuration(200*time.Millisecond, 2*e.pollInterval())):
	}
	e.stage("assert")
	post, ferr := e.fetchPost()
	if ferr != nil {
		return scenarioOutcome{VerdictHint: VerdictInconclusive, Reason: "post-trigger status readback failed: " + ferr.Error(), Assertions: []AssertionResult{{Type: "eventCount", Passed: false, Expected: 1, Actual: "readback failed"}}}
	}
	var hotkeyEvts []map[string]any
	for _, b := range post.biz {
		if b["type"] == "hotkey" {
			hotkeyEvts = append(hotkeyEvts, b)
		}
	}
	if hotkeyEvts == nil {
		hotkeyEvts = []map[string]any{}
	}
	expectedSource := e.opts.TriggerSource
	firstSource := ""
	if len(hotkeyEvts) > 0 {
		firstSource = asString(hotkeyEvts[0]["source"])
	}
	afterTC := findResourceTriggerCount(post.inv, "test-hotkey", beforeTC)
	delta := afterTC - beforeTC
	if _, ok := actRes["source"]; ok {
		// keep explicit check via returned source below
	}
	returnSource := asString(actRes["source"])
	asserts := []AssertionResult{
		AssertEventCount(hotkeyEvts, 1),
		AssertApplicationState(
			map[string]any{"eventSource": firstSource, "returnedSource": returnSource, "triggerCountDelta": delta},
			map[string]any{"eventSource": expectedSource, "returnedSource": expectedSource, "triggerCountDelta": 1},
		),
		AssertNoDiagnostic(post.diag, []string{"callback"}, []string{"error"}),
	}
	return scenarioOutcome{
		Assertions: asserts,
		StateReadback: map[string]any{
			"runtime": e.statusMap(post.st), "hotkeyEventCount": len(hotkeyEvts), "eventSource": firstSource,
			"triggerSource": expectedSource, "triggerCountDelta": delta,
		},
	}
}

func minDuration(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}

func countBizType(items []map[string]any, typ string) int {
	n := 0
	for _, it := range items {
		if asString(it["type"]) == typ {
			n++
		}
	}
	return n
}

func asIntMap(v any) map[string]int {
	out := map[string]int{}
	switch m := v.(type) {
	case map[string]int:
		for k, n := range m {
			out[k] = n
		}
	case map[string]any:
		for k, n := range m {
			out[k] = toInt(n, 0)
		}
	}
	return out
}

func findResourceTriggerCount(inv map[string]any, id string, fallback int) int {
	if res, ok := inv["resources"].([]map[string]any); ok {
		for _, r := range res {
			if asString(r["id"]) == id {
				return toInt(r["triggerCount"], 0)
			}
		}
	}
	return fallback
}

// 4. reload-no-duplicate-resources
func runReloadNoDuplicateResources(e *scenarioEnv) scenarioOutcome {
	e.stage("arrange")
	origBuild := e.baseBuildID
	origActiveBackup := e.saveActiveBackup()
	restoreAct := func(ctx context.Context) RestoreResult {
		return e.restoreActiveAndReload(ctx, origActiveBackup, origBuild)
	}
	built, berr := e.m.Build(e.ctx, "")
	if berr != nil {
		return scenarioOutcome{VerdictHint: VerdictFail, Reason: "reload baseline candidate build failed: " + redact(berr.Error())}
	}
	buildID := asString(built["buildId"])
	e.stage("act")
	runtimeIDs := []string{}
	reloadsOK := true
	for i := 0; i < 3; i++ {
		res, rerr := e.m.Reload(e.ctx, buildID)
		if rerr != nil {
			reloadsOK = false
			break
		}
		if rid := asString(res["runtimeId"]); rid != "" {
			runtimeIDs = append(runtimeIDs, rid)
		}
	}
	// Reset cursor baseline for final runtime after reloads (each runtime restarts seq at 1).
	e.captureSeqBaseline()
	e.stage("act")
	trigRes, terr := e.callScenarioBridge(e.ctx, "act", map[string]any{"subAction": "hotkey-direct"})
	_ = trigRes
	e.stage("wait/readback")
	Eventually(e.ctx, 5*time.Second, e.pollInterval(), func() (AssertionResult, bool) {
		post, err := e.fetchPost()
		if err != nil {
			return AssertionResult{Passed: false}, false
		}
		n := countBizType(post.biz, "hotkey")
		return AssertionResult{Type: "eventCount", Passed: n >= 1, Actual: n}, n >= 1
	})
	e.stage("assert")
	post, ferr := e.fetchPost()
	if ferr != nil {
		return scenarioOutcome{VerdictHint: VerdictInconclusive, Reason: "post-reload status readback failed", RestoreFn: restoreAct}
	}
	distinctRT := distinctStrings(runtimeIDs)
	var hkEvts []map[string]any
	for _, b := range post.biz {
		if b["type"] == "hotkey" {
			hkEvts = append(hkEvts, b)
		}
	}
	if hkEvts == nil {
		hkEvts = []map[string]any{}
	}
	var asserts []AssertionResult
	asserts = append(asserts, AssertApplicationState(
		map[string]any{"reloadsOK": reloadsOK, "distinctRuntimes": distinctRT, "triggerErrFree": terr == nil},
		map[string]any{"reloadsOK": true, "distinctRuntimes": 3, "triggerErrFree": true},
	))
	asserts = append(asserts,
		AssertInventoryCount(post.inv, "hotkey", 1),
		AssertEventCount(hkEvts, 1),
		AssertNoDiagnostic(post.diag, []string{"callback"}, []string{"error"}),
	)
	return scenarioOutcome{
		Assertions: asserts, RestoreFn: restoreAct,
		StateReadback: map[string]any{"runtime": e.statusMap(post.st), "reloadBuildId": buildID, "distinctRuntimeCount": distinctRT, "hotkeyCount": asIntMap(post.inv["counts"])["hotkey"]},
	}
}

func distinctStrings(in []string) int {
	m := map[string]bool{}
	for _, s := range in {
		m[s] = true
	}
	return len(m)
}

func findWindowByID(wins []map[string]any, id int) map[string]any {
	for _, w := range wins {
		if toInt(w["id"], -1) == id {
			return w
		}
	}
	return nil
}

func windowScreenUUID(w map[string]any) string {
	if sm := asMap(w["screen"]); sm != nil {
		return asString(sm["uuid"])
	}
	return asString(w["screenUuid"])
}

func windowScreenArea(w map[string]any) RectSpec {
	if sm := asMap(w["screen"]); sm != nil && sm["frame"] != nil {
		return rectFromAny(sm["frame"])
	}
	return rectFromAny(w["frame"])
}

func pickOwnedPair(e *scenarioEnv) (int, int) {
	ids := e.ownedWindowIDs()
	if len(ids) < 2 {
		return 0, 0
	}
	return ids[0], ids[1]
}

func restoreOwnedFramesAndFocus(e *scenarioEnv, idA, idB int, frameA, frameB map[string]any) func(ctx context.Context) RestoreResult {
	return func(ctx context.Context) RestoreResult {
		res := RestoreResult{Passed: true, Details: []string{}}
		moves := []map[string]any{}
		if frameA != nil && e.windowExistsCtx(ctx, idA) {
			moves = append(moves, map[string]any{"id": idA, "pid": e.helperPID, "target": frameA})
		}
		if frameB != nil && e.windowExistsCtx(ctx, idB) {
			moves = append(moves, map[string]any{"id": idB, "pid": e.helperPID, "target": frameB})
		}
		if len(moves) > 0 {
			if _, err := e.applyFrames(ctx, moves); err != nil {
				res.Passed = false
				res.Details = append(res.Details, "failed to restore window frames: "+err.Error())
			} else {
				res.Details = append(res.Details, "restored owned test window frames")
			}
		}
		if e.preFocusID != nil && e.windowExistsCtx(ctx, toInt(e.preFocusID, 0)) {
			if err := e.focusWindowCtx(ctx, e.preFocusID, 0); err != nil {
				res.Details = append(res.Details, "previous focus restore best-effort warning: "+err.Error())
			}
		}
		return res
	}
}

func (e *scenarioEnv) windowExistsCtx(ctx context.Context, id int) bool {
	all, err := e.listWindowsCtx(ctx)
	if err != nil {
		return false
	}
	for _, w := range all {
		if toInt(w["id"], -1) == id {
			return true
		}
	}
	return false
}

func (e *scenarioEnv) focusCurrentReadback(ctx context.Context) (any, error) {
	v, err := e.m.Caller.Call(ctx, "window.focused", map[string]any{"includeTitle": false})
	if err != nil {
		return nil, err
	}
	m := asMap(v)
	if m == nil {
		return nil, nil
	}
	if wm := asMap(m["window"]); wm != nil {
		return wm["id"], nil
	}
	return m["id"], nil
}

// 5. app-focus
func runAppFocus(e *scenarioEnv) scenarioOutcome {
	e.stage("arrange")
	if err := e.startOwnedHelper(); err != nil {
		return scenarioOutcome{VerdictHint: VerdictBlocked, Missing: []string{"owned test windows from build/testwindows"}, Reason: "owned test windows unavailable: " + err.Error()}
	}
	idA, idB := pickOwnedPair(e)
	targetID := idB
	all, _ := e.listWindows()
	if cur, _ := e.focusedWindowID(); cur != nil && toInt(cur, 0) == idB {
		targetID = idA
	}
	otherID := idA
	if targetID == idA {
		otherID = idB
	}
	wOther := findWindowByID(all, otherID)
	var otherFrameBefore any
	if wOther != nil {
		otherFrameBefore = wOther["frame"]
	}
	restoreFn := func(ctx context.Context) RestoreResult {
		res := RestoreResult{Passed: true, Details: []string{}}
		if e.preFocusID != nil && e.windowExistsCtx(ctx, toInt(e.preFocusID, 0)) {
			_ = e.focusWindowCtx(ctx, e.preFocusID, 0)
			res.Details = append(res.Details, "restored pre-scenario focus")
		}
		return res
	}

	e.stage("act")
	focusErr := e.focusWindow(targetID, e.helperPID)
	e.stage("wait/readback")
	Eventually(e.ctx, 5*time.Second, e.pollInterval(), func() (AssertionResult, bool) {
		fid, err := e.focusedWindowID()
		ok := err == nil && fid != nil && toInt(fid, 0) == targetID
		return AssertionResult{Type: "focusedWindow", Passed: ok, Expected: targetID, Actual: fid}, ok
	})
	lastFid, _ := e.focusedWindowID()
	allAfter, _ := e.listWindows()
	wOtherAfter := findWindowByID(allAfter, otherID)
	var otherFrameAfter any
	if wOtherAfter != nil {
		otherFrameAfter = wOtherAfter["frame"]
	}
	e.stage("assert")
	asserts := []AssertionResult{
		AssertFocusedWindow(lastFid, targetID),
		AssertApplicationState(map[string]any{"otherFrameUnchanged": jsonEqual(otherFrameBefore, otherFrameAfter) && otherFrameBefore != nil}, map[string]any{"otherFrameUnchanged": true}),
	}
	if focusErr != nil && e.outcomeUnknown {
		return scenarioOutcome{VerdictHint: VerdictInconclusive, Assertions: asserts, RestoreFn: restoreFn, Reason: "focus write outcome unknown; readback performed"}
	}
	return scenarioOutcome{Assertions: asserts, RestoreFn: restoreFn, StateReadback: map[string]any{"focusedId": lastFid, "targetWindowId": targetID, "runtime": map[string]any{"focusedId": lastFid}}}
}

// 6. window-split
func runWindowSplit(e *scenarioEnv) scenarioOutcome {
	e.stage("arrange")
	if err := e.startOwnedHelper(); err != nil {
		return scenarioOutcome{VerdictHint: VerdictBlocked, Missing: []string{"owned test windows from build/testwindows"}, Reason: err.Error()}
	}
	idA, idB := pickOwnedPair(e)
	all, _ := e.listWindows()
	wA := findWindowByID(all, idA)
	wB := findWindowByID(all, idB)
	if wA == nil || wB == nil {
		return scenarioOutcome{VerdictHint: VerdictBlocked, Missing: []string{"owned windows readable in window.list"}}
	}
	area := windowScreenArea(wA)
	if area.W <= 0 || area.H <= 0 {
		return scenarioOutcome{VerdictHint: VerdictBlocked, Missing: []string{"target screen frame available"}}
	}
	origA := rectSpecMap(rectFromAny(wA["frame"]))
	origB := rectSpecMap(rectFromAny(wB["frame"]))
	screenUUID := windowScreenUUID(wA)
	leftT, rightT := splitFrameSpec(area, 0.55)
	leftSpec := rectFromAny(leftT)
	rightSpec := rectFromAny(rightT)
	restoreFn := restoreOwnedFramesAndFocus(e, idA, idB, origA, origB)

	e.stage("act")
	moves := []map[string]any{
		{"id": idA, "pid": e.helperPID, "target": leftT},
		{"id": idB, "pid": e.helperPID, "target": rightT},
	}
	_, applyErr := e.applyFrames(e.ctx, moves)
	e.stage("wait/readback")
	Eventually(e.ctx, 6*time.Second, e.pollInterval(), func() (AssertionResult, bool) {
		wins, err := e.listWindows()
		if err != nil {
			return AssertionResult{Passed: false}, false
		}
		a1 := AssertWindowFrame(wins, idA, leftSpec, 3, screenUUID)
		a2 := AssertWindowFrame(wins, idB, rightSpec, 3, screenUUID)
		r := AssertionResult{Type: "windowFrame", Passed: a1.Passed && a2.Passed}
		return r, r.Passed
	})
	finalWins, _ := e.listWindows()
	e.stage("assert")
	asserts := []AssertionResult{
		AssertWindowFrame(finalWins, idA, leftSpec, 3, screenUUID),
		AssertWindowFrame(finalWins, idB, rightSpec, 3, screenUUID),
	}
	vh := ""
	if applyErr != nil && e.outcomeUnknown {
		vh = VerdictInconclusive
	}
	return scenarioOutcome{Assertions: asserts, RestoreFn: restoreFn, VerdictHint: vh, StateReadback: map[string]any{"windows": framesOfIDs(finalWins, idA, idB)}}
}

func framesOfIDs(wins []map[string]any, ids ...int) map[string]any {
	out := map[string]any{}
	for _, id := range ids {
		w := findWindowByID(wins, id)
		if w != nil {
			out[jsonInt(id)] = w["frame"]
		}
	}
	return out
}

// 7. layout-restore
func runLayoutRestore(e *scenarioEnv) scenarioOutcome {
	e.stage("arrange")
	if err := e.startOwnedHelper(); err != nil {
		return scenarioOutcome{VerdictHint: VerdictBlocked, Missing: []string{"owned test windows from build/testwindows"}, Reason: err.Error()}
	}
	idA, idB := pickOwnedPair(e)
	all, _ := e.listWindows()
	wA := findWindowByID(all, idA)
	wB := findWindowByID(all, idB)
	if wA == nil || wB == nil {
		return scenarioOutcome{VerdictHint: VerdictBlocked, Missing: []string{"owned windows readable in window.list"}}
	}
	origA := rectSpecMap(rectFromAny(wA["frame"]))
	origB := rectSpecMap(rectFromAny(wB["frame"]))
	screenUUID := windowScreenUUID(wA)
	specA := rectFromAny(origA)
	specB := rectFromAny(origB)
	beforeFocus := e.preFocusID
	restoreFn := restoreOwnedFramesAndFocus(e, idA, idB, origA, origB)

	e.stage("act")
	shiftA := map[string]any{"x": specA.X + 25, "y": specA.Y + 15, "w": specA.W - 20, "h": specA.H - 20}
	shiftB := map[string]any{"x": specB.X - 25, "y": specB.Y + 15, "w": specB.W - 20, "h": specB.H - 20}
	_, mErr := e.applyFrames(e.ctx, []map[string]any{
		{"id": idA, "pid": e.helperPID, "target": shiftA},
		{"id": idB, "pid": e.helperPID, "target": shiftB},
	})
	movedConfirmed := Eventually(e.ctx, 4*time.Second, e.pollInterval(), func() (AssertionResult, bool) {
		wins, err := e.listWindows()
		if err != nil {
			return AssertionResult{Passed: false}, false
		}
		sa := AssertWindowFrame(wins, idA, rectFromAny(shiftA), 3, screenUUID)
		sb := AssertWindowFrame(wins, idB, rectFromAny(shiftB), 3, screenUUID)
		return AssertionResult{Passed: sa.Passed && sb.Passed}, sa.Passed && sb.Passed
	})
	// Restore saved frames and focus.
	_, rErr := e.applyFrames(e.ctx, []map[string]any{
		{"id": idA, "pid": e.helperPID, "target": origA},
		{"id": idB, "pid": e.helperPID, "target": origB},
	})
	if beforeFocus != nil {
		_ = e.focusWindow(beforeFocus, 0)
	}
	e.stage("wait/readback")
	Eventually(e.ctx, 5*time.Second, e.pollInterval(), func() (AssertionResult, bool) {
		wins, err := e.listWindows()
		if err != nil {
			return AssertionResult{Passed: false}, false
		}
		a := AssertWindowFrame(wins, idA, specA, 2, screenUUID)
		b := AssertWindowFrame(wins, idB, specB, 2, screenUUID)
		return AssertionResult{Passed: a.Passed && b.Passed}, a.Passed && b.Passed
	})
	finalWins, _ := e.listWindows()
	finalFocus, _ := e.focusedWindowID()
	e.stage("assert")
	layoutOK := AssertWindowFrame(finalWins, idA, specA, 2, screenUUID).Passed && AssertWindowFrame(finalWins, idB, specB, 2, screenUUID).Passed
	asserts := []AssertionResult{
		AssertWindowFrame(finalWins, idA, specA, 2, screenUUID),
		AssertWindowFrame(finalWins, idB, specB, 2, screenUUID),
		AssertApplicationState(map[string]any{"perturbationConfirmedBeforeRestore": movedConfirmed.Passed, "moveErrors": mErr != nil || rErr != nil}, map[string]any{"perturbationConfirmedBeforeRestore": true, "moveErrors": false}),
		AssertRestoredState(RestoreResult{Passed: layoutOK, Details: []string{"window frames restored to saved baseline"}}),
	}
	_ = finalFocus
	return scenarioOutcome{Assertions: asserts, RestoreFn: restoreFn, StateReadback: map[string]any{"windows": framesOfIDs(finalWins, idA, idB), "restoredFocusId": finalFocus}}
}

// 8. target-window-closed
func runTargetWindowClosed(e *scenarioEnv) scenarioOutcome {
	e.stage("arrange")
	if err := e.startOwnedHelper(); err != nil {
		return scenarioOutcome{VerdictHint: VerdictBlocked, Missing: []string{"owned test windows from build/testwindows"}, Reason: err.Error()}
	}
	idA, idB := pickOwnedPair(e)
	targetID := idA
	otherID := idB
	beforeFrames := e.ownedWindowFrames()
	restoreFn := func(ctx context.Context) RestoreResult {
		res := RestoreResult{Passed: true, Details: []string{}}
		if e.preFocusID != nil && e.windowExistsCtx(ctx, toInt(e.preFocusID, 0)) {
			_ = e.focusWindowCtx(ctx, e.preFocusID, 0)
		}
		if err := e.closeOwnedHelper(ctx); err != nil {
			res.Details = append(res.Details, "helper close warning: "+err.Error())
		}
		// Mark helper cleanup already done for runner fallback.
		res.Details = append(res.Details, "closed owned test window and cleaned remaining owned test helper windows; closed window intentionally not resurrected")
		return res
	}

	e.stage("act")
	// Identity safety: confirm target window still belongs to owned helper PID immediately before close.
	allNow, _ := e.listWindows()
	wTarget := findWindowByID(allNow, targetID)
	if wTarget == nil || toInt(wTarget["pid"], 0) != e.helperPID {
		return scenarioOutcome{VerdictHint: VerdictInconclusive, Reason: "owned target window identity changed before close; aborting close for safety", RestoreFn: restoreFn}
	}
	closeRes, closeErr := e.callScenarioBridge(e.ctx, "act", map[string]any{"subAction": "close-test-window", "windowId": targetID})
	e.stage("wait/readback")
	Eventually(e.ctx, 6*time.Second, e.pollInterval(), func() (AssertionResult, bool) {
		all, err := e.listWindows()
		if err != nil {
			return AssertionResult{Passed: false}, false
		}
		gone := findWindowByID(all, targetID) == nil
		return AssertionResult{Type: "applicationState", Passed: gone, Actual: gone}, gone
	})
	allAfter, _ := e.listWindows()
	afterTargetPresent := findWindowByID(allAfter, targetID) != nil
	afterOtherPresent := findWindowByID(allAfter, otherID) != nil
	stAfter, _ := e.m.fetchStatus(e.ctx)
	e.stage("assert")
	asserts := []AssertionResult{
		AssertApplicationState(
			map[string]any{"targetPresent": afterTargetPresent, "otherPresent": afterOtherPresent, "closeAccepted": closeRes != nil && closeRes["ok"] == true, "closeErrFree": closeErr == nil, "runtimeReady": stAfter != nil && stAfter.Ready},
			map[string]any{"targetPresent": false, "otherPresent": true, "closeAccepted": true, "closeErrFree": true, "runtimeReady": true},
		),
		AssertUnchangedState(
			map[string]any{"otherFrame": asMap(beforeFrames[jsonInt(otherID)])},
			map[string]any{"otherFrame": frameOfWindowIn(allAfter, otherID)},
			nil,
		),
	}
	return scenarioOutcome{Assertions: asserts, RestoreFn: restoreFn, StateReadback: map[string]any{"closedWindowId": targetID, "targetPresentAfter": afterTargetPresent, "otherWindowPresentAfter": afterOtherPresent}}
}

func frameOfWindowIn(wins []map[string]any, id int) any {
	w := findWindowByID(wins, id)
	if w == nil {
		return nil
	}
	return w["frame"]
}

// 9. version-rollback
func runVersionRollback(e *scenarioEnv) scenarioOutcome {
	e.stage("arrange")
	origBuild := e.baseBuildID
	origActiveBackup := e.saveActiveBackup()
	restoreAct := func(ctx context.Context) RestoreResult {
		return e.restoreActiveAndReload(ctx, origActiveBackup, origBuild)
	}
	// Build and verify two versions into version store.
	b1, err1 := e.m.Build(e.ctx, "")
	if err1 != nil {
		return scenarioOutcome{VerdictHint: VerdictFail, Reason: "first version build failed"}
	}
	b1ID := asString(b1["buildId"])
	_, err1r := e.m.Reload(e.ctx, b1ID)
	if err1r != nil {
		return scenarioOutcome{VerdictHint: VerdictFail, Reason: "first version reload verification failed: " + redact(err1r.Error())}
	}
	b2, err2 := e.m.Build(e.ctx, "")
	if err2 != nil {
		return scenarioOutcome{VerdictHint: VerdictFail, Reason: "second version build failed"}
	}
	b2ID := asString(b2["buildId"])
	r2, err2r := e.m.Reload(e.ctx, b2ID)
	if err2r != nil {
		return scenarioOutcome{VerdictHint: VerdictFail, Reason: "second version reload verification failed: " + redact(err2r.Error())}
	}
	preRollbackRT := asString(r2["runtimeId"])
	candBefore, _ := os.ReadFile(e.m.candidatePathResolved())

	e.stage("act")
	rbRes, rbErr := e.m.Rollback(e.ctx, b1ID)
	e.stage("wait/readback")
	Eventually(e.ctx, 8*time.Second, e.pollInterval(), func() (AssertionResult, bool) {
		st, err := e.m.fetchStatus(e.ctx)
		good := err == nil && st != nil && st.Ready && st.BuildID != nil && *st.BuildID == b1ID
		return AssertionResult{Type: "versionLoaded", Passed: good}, good
	})
	stAfter, _ := e.m.fetchStatus(e.ctx)
	candAfter, _ := os.ReadFile(e.m.candidatePathResolved())
	e.stage("assert")
	asserts := []AssertionResult{}
	if stAfter != nil {
		asserts = append(asserts, AssertVersionLoaded(e.statusMap(stAfter), b1ID, "", preRollbackRT))
	} else {
		asserts = append(asserts, AssertionResult{Type: "versionLoaded", Passed: false, Expected: b1ID, Actual: nil})
	}
	asserts = append(asserts, AssertApplicationState(
		map[string]any{"rolledBack": rbErr == nil && rbRes["rolledBack"] == true, "fromBuildId": asString(rbRes["fromBuildId"]), "verifiedWindowQuery": rbRes["verifiedWindowQuery"] == true},
		map[string]any{"rolledBack": true, "fromBuildId": b2ID, "verifiedWindowQuery": true},
	))
	asserts = append(asserts, AssertUnchangedState(
		map[string]any{"candidateSHA": sha256Hex(candBefore)}, map[string]any{"candidateSHA": sha256Hex(candAfter)}, nil,
	))
	vh := ""
	if rbErr != nil && rbRes == nil {
		// Rollback error already results in failed assertions above unless unknown timeout.
		ce := &protocol.CodedError{}
		if errors.As(rbErr, &ce) && ce.Data["outcomeUnknown"] == true {
			vh = VerdictInconclusive
		}
	}
	return scenarioOutcome{
		Assertions: asserts, RestoreFn: restoreAct, VerdictHint: vh,
		StateReadback: map[string]any{"targetBuildId": b1ID, "preRollbackBuildId": b2ID, "runtime": e.statusMap(stAfter)},
	}
}

// 10. unknown-write-readback
func runUnknownWriteReadback(e *scenarioEnv) scenarioOutcome {
	e.stage("arrange")
	beforeWins, werr := e.listWindows()
	if werr != nil || len(beforeWins) == 0 {
		return scenarioOutcome{VerdictHint: VerdictBlocked, Missing: []string{"at least one readable standard window for focus readback"}, Reason: "no readable standard windows for idempotent focus probe"}
	}
	fid, _ := e.focusedWindowID()
	targetID := 0
	targetPID := 0
	for _, w := range beforeWins {
		if fid != nil && toInt(w["id"], 0) == toInt(fid, 0) {
			targetID = toInt(w["id"], 0)
			targetPID = toInt(w["pid"], 0)
			break
		}
	}
	if targetID == 0 {
		// Focus a window (may change focus only; window frames & buildId must stay unchanged).
		targetID = toInt(beforeWins[0]["id"], 0)
		targetPID = toInt(beforeWins[0]["pid"], 0)
	}
	framesBefore := map[string]any{}
	for _, w := range beforeWins {
		framesBefore[jsonInt(toInt(w["id"], 0))] = w["frame"]
	}
	stBefore, _ := e.m.fetchStatus(e.ctx)
	buildBefore := ""
	if stBefore != nil && stBefore.BuildID != nil {
		buildBefore = *stBefore.BuildID
	}

	e.stage("act")
	// Issue exactly one idempotent focus write under a 20ms context budget so real bridge timeout yields OutcomeUnknown.
	wctx, wcancel := context.WithTimeout(e.ctx, 20*time.Millisecond)
	_, werr2 := e.m.Caller.Call(wctx, "window.focus", map[string]any{"id": targetID, "pid": targetPID})
	wcancel()
	e.writeCalls++ // count ONLY this single logical write attempt (never retried)
	ce := &bridge.CallError{}
	outcomeUnknown := errors.As(werr2, &ce) && ce.OutcomeUnknown
	_ = werr2

	e.stage("wait/readback")
	readbackOK := false
	Eventually(e.ctx, 5*time.Second, e.pollInterval(), func() (AssertionResult, bool) {
		_, err := e.listWindows()
		readbackOK = err == nil
		return AssertionResult{Type: "applicationState", Passed: readbackOK}, readbackOK
	})
	afterWins, _ := e.listWindows()
	framesAfter := map[string]any{}
	for _, w := range afterWins {
		framesAfter[jsonInt(toInt(w["id"], 0))] = w["frame"]
	}
	stAfter, _ := e.m.fetchStatus(e.ctx)
	buildAfter := ""
	if stAfter != nil && stAfter.BuildID != nil {
		buildAfter = *stAfter.BuildID
	}
	e.stage("assert")
	asserts := []AssertionResult{
		AssertApplicationState(map[string]any{"logicalWriteAttempts": e.writeCalls}, map[string]any{"logicalWriteAttempts": 1}),
	}
	if readbackOK {
		asserts = append(asserts, AssertUnchangedState(
			map[string]any{"windowFrames": framesBefore, "buildId": buildBefore},
			map[string]any{"windowFrames": framesAfter, "buildId": buildAfter}, nil,
		))
	}
	vh := ""
	reason := ""
	if !readbackOK {
		vh = VerdictInconclusive
		reason = "write outcome unknown/timeout and subsequent window readback unavailable"
	} else if outcomeUnknown {
		reason = "write timed out with unknown outcome; readback verified unchanged state without replaying write"
	}
	return scenarioOutcome{
		Assertions: asserts, VerdictHint: vh, Reason: reason,
		StateReadback: map[string]any{"writeOutcomeUnknown": outcomeUnknown, "logicalWriteAttempts": e.writeCalls, "readbackOK": readbackOK, "runtime": map[string]any{"buildId": buildAfter}},
	}
}
