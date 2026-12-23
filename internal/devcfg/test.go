package devcfg

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"hs2-pilot/internal/bridge"
	"hs2-pilot/internal/config"
	"hs2-pilot/internal/protocol"
)

// TestHooks allows hermetic unit tests to inject owned test-window helpers without real GUI processes.
type TestHooks struct {
	StartHelper func(ctx context.Context, helperPath string) (TestHelperHandle, error)
}

type TestHelperHandle interface {
	PID() int
	Close() error
}

type realHelper struct {
	cmd    *exec.Cmd
	done   chan error
	exitCh chan error
	closed bool
}

func (h *realHelper) PID() int { return h.cmd.Process.Pid }

func (h *realHelper) exited() (bool, string) {
	select {
	case err := <-h.exitCh:
		h.exitCh <- err
		if err != nil {
			return true, err.Error()
		}
		return true, "exit 0"
	default:
		return false, ""
	}
}

func (h *realHelper) Close() error {
	if h.closed {
		return nil
	}
	h.closed = true
	_ = h.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-h.done:
		return nil
	case <-time.After(2 * time.Second):
		_ = h.cmd.Process.Kill()
		<-h.done
		return nil
	}
}

func defaultStartHelper(ctx context.Context, helperPath string) (TestHelperHandle, error) {
	cmd := exec.Command(helperPath)
	cmd.Env = append(os.Environ(), "LANG=en_US.UTF-8")
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	h := &realHelper{cmd: cmd, done: make(chan error, 1), exitCh: make(chan error, 2)}
	go func() { err := cmd.Wait(); h.done <- err; h.exitCh <- err }()
	return h, nil
}

type TestOpts struct {
	Suite           string
	Scenario        string
	Repeat          int
	StopOnFailure   *bool
	TraceID         string
	List            bool
	TriggerSource   string // direct (default) | physical
	Scopes          []string
	ScenarioTimeout time.Duration
	PollInterval    time.Duration
}

type scenarioSpec struct {
	Name           string
	Description    string
	Layer          string
	RequiredScopes []string
	Timeout        time.Duration
	Run            func(env *scenarioEnv) scenarioOutcome
}

type scenarioOutcome struct {
	Assertions     []AssertionResult
	StateReadback  map[string]any
	VerdictHint    string // "" (derive from assertions), fail, blocked, inconclusive
	Reason         string
	Missing        []string
	RestoreFn      func(ctx context.Context) RestoreResult
	AssertionNotes map[string]any
}

var scenarioSpecs = buildScenarioRegistry()

func scenarioNames() []string {
	out := make([]string, 0, len(scenarioSpecs))
	for _, k := range []string{
		"build-error-no-deploy", "init-error-recovery", "hotkey-single-fire", "reload-no-duplicate-resources",
		"app-focus", "window-split", "layout-restore", "target-window-closed", "version-rollback", "unknown-write-readback",
	} {
		out = append(out, k)
	}
	return out
}

func buildScenarioRegistry() map[string]scenarioSpec {
	m := map[string]scenarioSpec{}
	add := func(s scenarioSpec) { m[s.Name] = s }
	add(scenarioSpec{"build-error-no-deploy", "TS build failure leaves old candidate and running bundle untouched", "integration", []string{"dev"}, 90 * time.Second, runBuildErrorNoDeploy})
	add(scenarioSpec{"init-error-recovery", "Init exception recovers previous bundle and verifies version", "integration", []string{"dev"}, 120 * time.Second, runInitErrorRecovery})
	add(scenarioSpec{"hotkey-single-fire", "One hotkey action produces exactly one semantic event with source tagging", "integration", []string{"dev"}, 45 * time.Second, runHotkeySingleFire})
	add(scenarioSpec{"reload-no-duplicate-resources", "Repeated reloads do not accumulate controlled hotkeys and still single-fire", "integration", []string{"dev"}, 120 * time.Second, runReloadNoDuplicateResources})
	add(scenarioSpec{"app-focus", "Focus an owned test window and read back focusedWindow by ID", "integration", []string{"dev", "inspect"}, 60 * time.Second, runAppFocus})
	add(scenarioSpec{"window-split", "Split two owned test windows into halves and verify frames", "integration", []string{"dev", "inspect", "layout"}, 60 * time.Second, runWindowSplit})
	add(scenarioSpec{"layout-restore", "Save, move and restore two owned test windows geometry and focus", "integration", []string{"dev", "inspect", "layout"}, 60 * time.Second, runLayoutRestore})
	add(scenarioSpec{"target-window-closed", "Close an owned target window and verify disappearance without side effects", "integration", []string{"dev", "inspect"}, 60 * time.Second, runTargetWindowClosed})
	add(scenarioSpec{"version-rollback", "Manually roll back between two verified versions with full readback", "integration", []string{"dev"}, 180 * time.Second, runVersionRollback})
	add(scenarioSpec{"unknown-write-readback", "Unknown write outcome performs bounded readback without blind write replay", "integration", []string{"dev", "inspect"}, 45 * time.Second, runUnknownWriteReadback})
	return m
}

var lifecycleStages = []string{"discover", "preflight", "arrange", "act", "wait/readback", "assert", "restore"}

func hasScope(scopes []string, s string) bool {
	for _, x := range scopes {
		if x == s {
			return true
		}
	}
	return false
}

// StarterUnitTestJS is written by dev setup into <project>/test/split-math.test.mjs for pure Node unit tests.
const StarterUnitTestJS = `import test from 'node:test';
import assert from 'node:assert/strict';

function splitWidths(w, ratio) {
  const left = Math.round(w * ratio);
  return [left, w - left];
}

test('pure split math sums to full width', () => {
  const [l, r] = splitWidths(1440, 0.55);
  assert.equal(l + r, 1440);
  assert.ok(l > r);
});

test('invalid ratio rejected by guard', () => {
  const guard = (ratio) => ratio >= 0.3 && ratio <= 0.7;
  assert.equal(guard(0.5), true);
  assert.equal(guard(0.9), false);
});
`

func (m *Manager) nodeBinary() (string, error) {
	node := m.Cfg.DevNodePath
	if node != "" {
		return node, nil
	}
	p, err := exec.LookPath("node")
	if err != nil || p == "" {
		return "", errors.New("node binary not found")
	}
	return p, nil
}

func (m *Manager) Test(ctx context.Context, opts TestOpts) (map[string]any, error) {
	if !m.Cfg.DevEnabled {
		return nil, protocol.E("DEV_DISABLED", "dev test disabled in config", "set devEnabled=true and restart service")
	}
	if opts.Suite == "" {
		opts.Suite = "integration"
	}
	if opts.Suite != "unit" && opts.Suite != "integration" {
		return nil, protocol.E("INVALID_ARGUMENT", "suite must be unit or integration", "")
	}
	if opts.Repeat == 0 {
		opts.Repeat = 1
	}
	if opts.Repeat < 1 || opts.Repeat > 10 {
		return nil, protocol.E("INVALID_ARGUMENT", "repeat must be in [1,10]", "")
	}
	if opts.TriggerSource == "" {
		opts.TriggerSource = "direct"
	}
	if opts.TriggerSource != "direct" && opts.TriggerSource != "physical" {
		return nil, protocol.E("INVALID_ARGUMENT", "triggerSource must be direct or physical", "")
	}
	if len(opts.TraceID) > 100 || strings.ContainsAny(opts.TraceID, "\r\n\t ") {
		return nil, protocol.E("INVALID_ARGUMENT", "traceId must not contain whitespace or exceed 100 characters", "")
	}
	stopOnFailure := true
	if opts.StopOnFailure != nil {
		stopOnFailure = *opts.StopOnFailure
	}
	if opts.PollInterval <= 0 {
		opts.PollInterval = 150 * time.Millisecond
	}

	if opts.List {
		catalog := []map[string]any{}
		for _, name := range scenarioNames() {
			s := scenarioSpecs[name]
			catalog = append(catalog, map[string]any{
				"name": s.Name, "description": s.Description, "layer": s.Layer,
				"requiredScopes": s.RequiredScopes, "timeoutSec": int(s.Timeout.Seconds()),
			})
		}
		var liveCatalog any
		if st, err := m.fetchStatus(ctx); err == nil && st != nil {
			liveCatalog = st.ScenarioCatalog
		}
		return map[string]any{
			"suite": opts.Suite, "layer": "catalog",
			"layers": map[string]any{
				"static":      "TypeScript typecheck and syntax/declaration checks (D1 Builder diagnostics)",
				"unit":        "Pure-logic Node node:test suite in fixed <devProjectDir>/test directory (no real HS2 access)",
				"integration": "Real HS2 scenarios with lifecycle, standard assertions, readback and restore",
				"release":     "Repeated soak/fault-injection/P0-P5 regression driver (tests/script_dev_e2e.py)",
			},
			"scenarios": catalog, "scenarioNames": scenarioNames(), "liveBundleScenarioCatalog": liveCatalog,
			"lifecycleStages": lifecycleStages,
		}, nil
	}

	if opts.Suite == "unit" {
		return m.runUnitSuite(ctx, opts), nil
	}
	spec, ok := scenarioSpecs[opts.Scenario]
	if opts.Scenario == "" {
		return nil, protocol.E("INVALID_ARGUMENT", "integration dev test requires scenario (use --list to see fixed scenarios)", "list scenarios via hs2-pilot dev test --list")
	}
	if !ok {
		return nil, protocol.E("INVALID_ARGUMENT", "unknown fixed scenario: "+opts.Scenario, "list scenarios via hs2-pilot dev test --list")
	}
	// Allow caller to shorten timeout (for hermetic tests) but never exceed registered scenario timeout by default.
	perAttemptTimeout := spec.Timeout
	if opts.ScenarioTimeout > 0 {
		perAttemptTimeout = opts.ScenarioTimeout
	}
	// Total budget stays comfortably under HTTP client/server timeouts.
	totalBudget := time.Duration(opts.Repeat)*perAttemptTimeout + 30*time.Second
	if totalBudget > 6*time.Minute {
		totalBudget = 6 * time.Minute
	}
	tctx, tcancel := context.WithTimeout(ctx, totalBudget)
	defer tcancel()

	runID := NewRunID("run")
	traceID := opts.TraceID
	if traceID == "" {
		traceID = NewTraceID()
	}
	var results []AttemptResult

	// Preflight scope check shared for all attempts (before executing any scenario side effects).
	missingScopes := []string{}
	for _, s := range spec.RequiredScopes {
		if !hasScope(opts.Scopes, s) {
			missingScopes = append(missingScopes, s)
		}
	}

	for i := 1; i <= opts.Repeat; i++ {
		if tctx.Err() != nil || len(missingScopes) > 0 {
			// Either canceled/timeout or permission blocked: record non-executed attempt(s).
			verdict := VerdictBlocked
			reason := "missing required scopes for scenario window operations: " + strings.Join(missingScopes, ",")
			missing := append([]string{}, missingScopes...)
			if tctx.Err() != nil {
				verdict = VerdictInconclusive
				reason = "call context canceled or total timeout reached before attempt " + jsonInt(i)
				missing = []string{"completed execution window"}
			}
			rctx, rcancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = rctx
			rcancel()
			res := AttemptResult{
				Attempt: i, TraceID: traceID, Verdict: verdict, Reason: reason,
				DurationMS: 0, Assertions: []AssertionResult{}, StateReadback: map[string]any{},
				Restore: RestoreResult{Passed: true, Details: []string{"scenario body not executed; no resources created"}},
				Stages:  []string{}, Evidence: map[string]any{"missingConditions": missing},
			}
			results = append(results, res)
			break
		}
		actx, acancel := context.WithTimeout(tctx, perAttemptTimeout)
		env := &scenarioEnv{
			m: m, ctx: actx, spec: spec, opts: opts,
			attempt: i, runToken: "tok-" + randHexSuffix(5), traceID: traceID + "-a" + jsonInt(i),
			stages: []string{}, createdFiles: []string{},
		}
		startT := time.Now()
		att := runOneScenarioAttempt(env)
		acancel()
		att.Attempt = i
		att.TraceID = traceID
		att.DurationMS = time.Since(startT).Milliseconds()
		if att.StateReadback == nil {
			att.StateReadback = map[string]any{}
		}
		if att.Evidence == nil {
			att.Evidence = map[string]any{}
		}
		att.Evidence["attemptTraceId"] = env.traceID
		att.Evidence["runToken"] = env.runToken
		if opts.TriggerSource != "" {
			att.Evidence["triggerSource"] = opts.TriggerSource
		}
		results = append(results, att)
		if stopOnFailure && att.Verdict != VerdictPass {
			break
		}
	}

	verdict, passed, failed, blocked, inconclusive := ComputeVerdict(results)
	missingAgg := []string{}
	seenMissing := map[string]bool{}
	for _, r := range results {
		if rm, ok := r.Evidence["missingConditions"].([]string); ok {
			for _, m := range rm {
				if !seenMissing[m] {
					seenMissing[m] = true
					missingAgg = append(missingAgg, m)
				}
			}
		}
	}
	report := map[string]any{
		"ok": verdict == VerdictPass, "runId": runID, "traceId": traceID,
		"suite": "integration", "layer": "integration", "scenario": opts.Scenario,
		"verdict": verdict, "attempts": len(results), "requestedRepeat": opts.Repeat,
		"passed": passed, "failed": failed, "blocked": blocked, "inconclusive": inconclusive,
		"results": results, "lifecycleStages": lifecycleStages, "triggerSource": opts.TriggerSource,
	}
	if len(missingAgg) > 0 {
		report["missingEvidence"] = missingAgg
	}

	buildID := ""
	if st, err := m.fetchStatus(context.Background()); err == nil && st != nil && st.BuildID != nil {
		buildID = *st.BuildID
	}
	report["buildId"] = buildID

	// Record run (cap 50), then export redacted evidence bundle with same runId, then persist summary with debugBundle link.
	m.recordRun(report)
	expCtx, expCancel := context.WithTimeout(context.Background(), 30*time.Second)
	exp, expErr := m.DebugExport(expCtx, DebugExportOpts{RunID: runID})
	expCancel()
	if expErr == nil {
		report["debugBundle"] = "diagnostics/" + runID
		report["debugComplete"] = exp["complete"]
	} else {
		report["debugExportError"] = redact(expErr.Error())
	}
	// Update stored run map with debugBundle linkage and persist summary including bundle path.
	m.recordRun(report)
	m.saveRunSummary(runID, report)
	return report, nil
}

func (m *Manager) saveRunSummary(runID string, report map[string]any) {
	dir := filepath.Join(m.stateDir(), "test-runs")
	if config.EnsurePrivateDir(dir) != nil {
		return
	}
	summary := map[string]any{
		"runId": runID, "traceId": report["traceId"], "suite": report["suite"], "layer": report["layer"],
		"scenario": report["scenario"], "verdict": report["verdict"], "attempts": report["attempts"],
		"passed": report["passed"], "failed": report["failed"], "blocked": report["blocked"],
		"inconclusive": report["inconclusive"], "debugBundle": report["debugBundle"], "savedAt": time.Now().UTC().Format(time.RFC3339),
	}
	b, err := json.Marshal(summary)
	if err != nil {
		return
	}
	_ = config.AtomicWrite(filepath.Join(dir, runID+".json"), b, 0600)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type fEnt struct {
		name string
		mt   time.Time
	}
	var files []fEnt
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), "run-") || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		if info, err := e.Info(); err == nil {
			files = append(files, fEnt{e.Name(), info.ModTime()})
		}
	}
	// Keep newest 50 summaries (insertion sort small N to avoid extra import).
	for i := 1; i < len(files); i++ {
		for j := i; j > 0 && files[j].mt.After(files[j-1].mt); j-- {
			files[j], files[j-1] = files[j-1], files[j]
		}
	}
	for i := 50; i < len(files); i++ {
		_ = os.Remove(filepath.Join(dir, files[i].name))
	}
}

func (m *Manager) runUnitSuite(ctx context.Context, opts TestOpts) map[string]any {
	runID := NewRunID("run")
	traceID := opts.TraceID
	if traceID == "" {
		traceID = NewTraceID()
	}
	report := map[string]any{
		"runId": runID, "traceId": traceID, "suite": "unit", "layer": "unit", "scenario": "pure-node-unit",
		"accessesRealHS2": false,
	}
	finish := func(results []AttemptResult, missing []string, reason string) map[string]any {
		verdict, passed, failed, blocked, inconclusive := ComputeVerdict(results)
		report["verdict"] = verdict
		report["ok"] = verdict == VerdictPass
		report["attempts"] = len(results)
		report["passed"] = passed
		report["failed"] = failed
		report["blocked"] = blocked
		report["inconclusive"] = inconclusive
		report["results"] = results
		if len(missing) > 0 {
			report["missingEvidence"] = missing
		}
		if reason != "" {
			report["reason"] = reason
		}
		report["debugBundleNote"] = "unit suite runs pure logic only and does not query live HS2 for debug bundles"
		m.recordRun(report)
		m.saveRunSummary(runID, report)
		return report
	}

	projDir := m.Cfg.DevProjectDir
	testDir := filepath.Join(projDir, "test")
	if projDir == "" {
		return finish([]AttemptResult{unitBlockedAttempt("devProjectDir is not configured")}, []string{"devProjectDir"}, "unit test discovery directory not configured")
	}
	fi, err := os.Lstat(testDir)
	if err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return finish([]AttemptResult{unitBlockedAttempt("fixed unit test directory missing or symlink")}, []string{"<devProjectDir>/test directory"}, "fixed unit test directory not found")
	}
	hasFiles := false
	if entries, rerr := os.ReadDir(testDir); rerr == nil {
		for _, e := range entries {
			n := e.Name()
			if strings.HasSuffix(n, ".test.mjs") || strings.HasSuffix(n, ".test.js") || strings.HasSuffix(n, ".test.cjs") {
				hasFiles = true
			}
		}
	}
	if !hasFiles {
		return finish([]AttemptResult{unitBlockedAttempt("no *.test.mjs/*.test.js files in fixed test dir")}, []string{"unit test files in <devProjectDir>/test"}, "no unit test files discovered")
	}
	nodePath, nerr := m.nodeBinary()
	if nerr != nil {
		return finish([]AttemptResult{unitBlockedAttempt("node binary not found")}, []string{"node"}, "node is required for unit suite")
	}

	timeout := 60 * time.Second
	if opts.ScenarioTimeout > 0 {
		timeout = opts.ScenarioTimeout
	}
	uctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(uctx, nodePath, "--test", "--test-reporter=tap")
	cmd.Dir = testDir
	cmd.WaitDelay = 2 * time.Second
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/local/bin", "LANG=en_US.UTF-8"}
	stdout := &streamCap{max: 256 * 1024}
	stderr := &streamCap{max: 64 * 1024}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	start := time.Now()
	runErr := cmd.Run()

	assertions := parseTAPAssertions(stdout.buf.String())
	var details []string
	if stderr.buf.Len() > 0 {
		details = append(details, redactSnippet(stderr.buf.String()))
	}
	att := AttemptResult{
		Attempt: 1, TraceID: traceID, DurationMS: time.Since(start).Milliseconds(),
		Assertions: assertions, StateReadback: map[string]any{}, Restore: RestoreResult{Passed: true, Details: []string{"unit suite created no persistent or GUI resources"}},
		Stages: []string{"discover", "preflight", "act", "assert"},
	}
	switch {
	case uctx.Err() == context.DeadlineExceeded:
		att.Verdict = VerdictInconclusive
		att.Reason = "unit test run exceeded timeout"
	case uctx.Err() != nil || errors.Is(runErr, context.Canceled):
		att.Verdict = VerdictInconclusive
		att.Reason = "unit test run canceled"
	default:
		failedAny := false
		passCount := 0
		for _, a := range assertions {
			if a.Passed {
				passCount++
			} else {
				failedAny = true
			}
		}
		if failedAny || runErr != nil || passCount == 0 {
			att.Verdict = VerdictFail
			if runErr != nil {
				details = append(details, "node --test exited with error")
			}
		} else {
			att.Verdict = VerdictPass
		}
	}
	att.Evidence = map[string]any{"nodeOutput": details, "testDir": redact(testDir)}
	return finish([]AttemptResult{att}, nil, "")
}

func unitBlockedAttempt(reason string) AttemptResult {
	return AttemptResult{
		Attempt: 1, Verdict: VerdictBlocked, Reason: reason, Assertions: []AssertionResult{},
		StateReadback: map[string]any{}, Restore: RestoreResult{Passed: true, Details: []string{"nothing to restore"}},
	}
}

var tapLineRe = regexp.MustCompile(`^((?:ok|not ok))\s+\d+\s+-\s+(.+)$`)

func parseTAPAssertions(tap string) []AssertionResult {
	var out []AssertionResult
	for _, line := range strings.Split(tap, "\n") {
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			continue // top-level TAP entries only (avoid double counting subtests)
		}
		m := tapLineRe.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		passed := m[1] == "ok"
		name := redactSnippet(m[2])
		out = append(out, AssertionResult{
			Type: "nodeTestFile", Passed: passed, Expected: true, Actual: passed,
			Evidence: []any{map[string]any{"kind": "tap", "name": name, "ok": passed}}, Message: name,
		})
	}
	return out
}

func redactSnippet(s string) string {
	r := []rune(s)
	if len(r) > 400 {
		return string(r[:400])
	}
	return s
}

// runScenarioBridge wraps a single bridge dev.scenario call and tracks writes/outcomeUnknown in env.
func (e *scenarioEnv) callScenarioBridge(ctx context.Context, action string, params map[string]any) (map[string]any, error) {
	args := map[string]any{"action": action}
	if params != nil {
		if _, ok := params["scenario"]; !ok {
			params["scenario"] = e.spec.Name
		}
		if _, ok := params["runToken"]; !ok {
			params["runToken"] = e.runToken
		}
		args["params"] = params
	}
	res, err := e.m.Caller.Call(ctx, "dev.scenario", args)
	if err != nil {
		var be *bridge.CallError
		if errors.As(err, &be) && be.OutcomeUnknown {
			e.outcomeUnknown = true
		}
	}
	return asMap(res), err
}

type scenarioEnv struct {
	m            *Manager
	ctx          context.Context
	spec         scenarioSpec
	opts         TestOpts
	attempt      int
	runToken     string
	traceID      string
	stages       []string
	createdFiles []string
	cleanupFns   []func(context.Context) error

	baseDiagSeq   int
	baseBizSeq    int
	baseBuildID   string
	baseRuntimeID string

	helper               TestHelperHandle
	helperPID            int
	helperSpawnRetries   int
	cleanupFnsRegistered bool
	ownedWindows         []map[string]any
	preFocusID           any
	extraBaseline        map[string]any

	writeCalls          int
	outcomeUnknown      bool
	cancelledOrTimedOut bool
}

func latestSeqOf(list []map[string]any) int {
	maxS := 0
	for _, e := range list {
		if s := toInt(e["seq"], 0); s > maxS {
			maxS = s
		}
	}
	return maxS
}

func (e *scenarioEnv) captureSeqBaseline() {
	if st, err := e.m.fetchStatus(e.ctx); err == nil && st != nil {
		e.baseDiagSeq = latestSeqOf(st.Events)
		e.baseBizSeq = latestSeqOf(st.BizEvents)
		if st.BuildID != nil {
			e.baseBuildID = *st.BuildID
		}
		e.baseRuntimeID = st.RuntimeID
	}
}

func (e *scenarioEnv) fetchPost() (postEvents *postSnapshot, err error) {
	st, err := e.m.fetchStatus(e.ctx)
	if err != nil {
		return nil, err
	}
	var activeBundle string
	if e.m.Cfg.DevTestConfigDir != "" {
		activeBundle = filepath.Join(e.m.Cfg.DevTestConfigDir, "bundle.js")
	}
	mapFn := e.m.mappedStackFor(activeBundle)
	var diag []map[string]any
	for _, raw := range st.Events {
		if toInt(raw["seq"], 0) > e.baseDiagSeq {
			diag = append(diag, formatDiagnosticItem(raw, st.RuntimeID, activeBundle, mapFn))
		}
	}
	var biz []map[string]any
	for _, raw := range st.BizEvents {
		if toInt(raw["seq"], 0) > e.baseBizSeq {
			biz = append(biz, formatBizEventItem(raw, st.RuntimeID))
		}
	}
	if diag == nil {
		diag = []map[string]any{}
	}
	if biz == nil {
		biz = []map[string]any{}
	}
	return &postSnapshot{diag: diag, biz: biz, inv: inventoryFromStatus(st), st: st}, nil
}

type postSnapshot struct {
	diag []map[string]any
	biz  []map[string]any
	inv  map[string]any
	st   *statusPayload
}

func toMapSlice(v any) []map[string]any {
	if arr, ok := v.([]map[string]any); ok {
		return arr
	}
	var out []map[string]any
	raw, _ := json.Marshal(v)
	_ = json.Unmarshal(raw, &out)
	return out
}

func (e *scenarioEnv) listWindows() ([]map[string]any, error) {
	v, err := e.m.Caller.Call(e.ctx, "window.list", map[string]any{"includeTitle": false})
	if err != nil {
		return nil, err
	}
	return toMapSlice(v), nil
}

func (e *scenarioEnv) focusedWindowID() (any, error) {
	v, err := e.m.Caller.Call(e.ctx, "window.focused", map[string]any{"includeTitle": false})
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
	if m["id"] != nil {
		return m["id"], nil
	}
	return nil, nil
}

func (e *scenarioEnv) focusWindow(id any, pid int) error {
	e.writeCalls++
	args := map[string]any{"id": id}
	if pid > 0 {
		args["pid"] = pid
	}
	_, err := e.m.Caller.Call(e.ctx, "window.focus", args)
	if err != nil {
		var be *bridge.CallError
		if errors.As(err, &be) && be.OutcomeUnknown {
			e.outcomeUnknown = true
		}
	}
	return err
}

func (e *scenarioEnv) applyFrames(ctx context.Context, moves []map[string]any) (map[string]any, error) {
	e.writeCalls++
	v, err := e.m.Caller.Call(ctx, "windows.applyFrames", map[string]any{"moves": moves, "skipMatching": true, "tolerance": 2})
	if err != nil {
		var be *bridge.CallError
		if errors.As(err, &be) && be.OutcomeUnknown {
			e.outcomeUnknown = true
		}
		return nil, err
	}
	return asMap(v), nil
}

func (e *scenarioEnv) focusWindowCtx(ctx context.Context, id any, pid int) error {
	e.writeCalls++
	args := map[string]any{"id": id}
	if pid > 0 {
		args["pid"] = pid
	}
	_, err := e.m.Caller.Call(ctx, "window.focus", args)
	return err
}

func (e *scenarioEnv) closeOwnedHelper(ctx context.Context) error {
	if e.helper == nil {
		return nil
	}
	pid := e.helperPID
	err := e.helper.Close()
	e.helper = nil
	// Bounded verification that helper windows are gone from window list.
	Eventually(ctx, 4*time.Second, e.pollInterval(), func() (AssertionResult, bool) {
		rem := 0
		if all, lerr := e.listWindowsCtx(ctx); lerr == nil {
			for _, w := range all {
				if toInt(w["pid"], 0) == pid {
					rem++
				}
			}
		}
		r := AssertionResult{Type: "applicationState", Passed: rem == 0, Actual: rem, Expected: 0}
		return r, rem == 0
	})
	_ = ctx
	return err
}

func (e *scenarioEnv) listWindowsCtx(ctx context.Context) ([]map[string]any, error) {
	v, err := e.m.Caller.Call(ctx, "window.list", map[string]any{"includeTitle": false})
	if err != nil {
		return nil, err
	}
	return toMapSlice(v), nil
}

func (e *scenarioEnv) startOwnedHelper() error {
	helperPath := ""
	if e.m.Cfg.DevToolsDir != "" {
		helperPath = filepath.Join(filepath.Dir(e.m.Cfg.DevToolsDir), "build", "testwindows")
	}
	starter := defaultStartHelper
	if e.m.Hooks != nil && e.m.Hooks.StartHelper != nil {
		starter = e.m.Hooks.StartHelper
	}
	if helperPath == "" {
		if e.m.Hooks == nil || e.m.Hooks.StartHelper == nil {
			return errors.New("test helper path not configured")
		}
	}
	if e.m.Hooks == nil || e.m.Hooks.StartHelper == nil {
		if fi, err := os.Stat(helperPath); err != nil || fi.Mode()&0111 == 0 {
			return errors.New("testwindows helper binary not executable at " + helperPath + " (run make e2e-helpers)")
		}
	}
	// Capture focus before opening test windows.
	e.preFocusID, _ = e.focusedWindowID()

	// Arrange-only resilience: if an unbundled AppKit helper process starts but registers zero windows with
	// the WindowServer (observed ~1/60 under rapid open/close cycles), close it and spawn at most one replacement
	// before any scenario action executes. Retry count is always recorded in evidence.
	var lastErr error
	maxSpawns := 2
	for spawnIdx := 0; spawnIdx < maxSpawns; spawnIdx++ {
		h, err := starter(e.ctx, helperPath)
		if err != nil {
			lastErr = err
			continue
		}
		e.helper = h
		e.helperPID = h.PID()
		var found []map[string]any
		var lastListErr string
		maxSeen := 0
		polls := 0
		Eventually(e.ctx, 6*time.Second, e.opts.PollInterval, func() (AssertionResult, bool) {
			polls++
			if rh, ok := h.(*realHelper); ok {
				if exited, info := rh.exited(); exited {
					return AssertionResult{Type: "applicationState", Passed: false, Message: "helper exited prematurely: " + info}, true
				}
			}
			all, lerr := e.listWindows()
			var mine []map[string]any
			if lerr != nil {
				lastListErr = redact(lerr.Error())
			} else {
				lastListErr = ""
				for _, w := range all {
					if toInt(w["pid"], 0) == e.helperPID && w["isStandard"] != false {
						mine = append(mine, w)
					}
				}
			}
			if len(mine) > maxSeen {
				maxSeen = len(mine)
			}
			found = mine
			r := AssertionResult{Type: "applicationState", Passed: len(mine) >= 2, Expected: 2, Actual: len(mine)}
			return r, len(mine) >= 2
		})
		if len(found) >= 2 {
			e.ownedWindows = found
			e.helperSpawnRetries = spawnIdx
			if e.cleanupFnsRegistered == false {
				e.cleanupFns = append(e.cleanupFns, func(ctx context.Context) error {
					return e.closeOwnedHelper(ctx)
				})
				e.cleanupFnsRegistered = true
			}
			return nil
		}
		_ = h.Close()
		e.helper = nil
		lastErr = errors.New("helper did not expose 2 windows (polls=" + jsonInt(polls) + ", maxSeen=" + jsonInt(maxSeen) + ", pid=" + jsonInt(h.PID()) + ", lastErr=" + lastListErr + ")")
	}
	return lastErr
}

func (e *scenarioEnv) ownedWindowFrames() map[string]any {
	all, _ := e.listWindowsCtx(context.Background())
	out := map[string]any{}
	for _, id := range e.ownedWindowIDs() {
		for _, w := range all {
			if toInt(w["id"], -1) == id {
				out[jsonInt(id)] = w["frame"]
			}
		}
	}
	return out
}

func (e *scenarioEnv) ownedWindowIDs() []int {
	ids := []int{}
	for _, w := range e.ownedWindows {
		ids = append(ids, toInt(w["id"], 0))
	}
	return ids
}

func (e *scenarioEnv) windowExists(id int) bool {
	all, err := e.listWindows()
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

func (e *scenarioEnv) pollInterval() time.Duration {
	if e.opts.PollInterval > 0 {
		return e.opts.PollInterval
	}
	return 150 * time.Millisecond
}

func (e *scenarioEnv) statusMap(st *statusPayload) map[string]any {
	if st == nil {
		return map[string]any{}
	}
	return map[string]any{"buildId": buildIDOf(st), "runtimeId": st.RuntimeID, "ready": st.Ready, "stage": st.Stage}
}

func splitFrameSpec(area RectSpec, ratio float64) (left, right map[string]any) {
	lw := float64(int(area.W*ratio + 0.5))
	return map[string]any{"x": area.X, "y": area.Y, "w": lw, "h": area.H},
		map[string]any{"x": area.X + lw, "y": area.Y, "w": area.W - lw, "h": area.H}
}

func rectFromAny(v any) RectSpec {
	m := asMap(v)
	if m == nil {
		return RectSpec{}
	}
	x, _ := toFloat(m["x"])
	y, _ := toFloat(m["y"])
	w, _ := toFloat(m["w"])
	h, _ := toFloat(m["h"])
	return RectSpec{x, y, w, h}
}

func rectSpecMap(r RectSpec) map[string]any {
	return map[string]any{"x": r.X, "y": r.Y, "w": r.W, "h": r.H}
}

func jsonInt(n int) string { return strconv.Itoa(n) }
