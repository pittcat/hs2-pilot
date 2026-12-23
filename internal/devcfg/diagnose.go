package devcfg

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"hs2-pilot/internal/protocol"
)

type reqIDCtxKey struct{}

// WithRequestID attaches the MCP/CLI request correlation ID to ctx.
func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, reqIDCtxKey{}, id)
}

// RequestIDFromContext reads the request correlation ID if present.
func RequestIDFromContext(ctx context.Context) string {
	s, _ := ctx.Value(reqIDCtxKey{}).(string)
	return s
}

type DiagnoseOpts struct {
	TraceID          string
	BuildID          string
	CompareToBuildID string
	IncludeEvents    *bool
	IncludeState     *bool
}

type diagInput struct {
	RequestID        string
	OptTraceID       string
	TraceID          string
	OptBuildID       string
	CompareToBuildID string
	IncludeState     bool
	DevEnabled       bool
	Status           *statusPayload
	StatusErr        string
	Health           map[string]any
	HealthErr        string
	CandidateBuildID string
	CandidateMeta    map[string]any
	LastBuild        map[string]any
	LastReload       map[string]any
	LastTest         map[string]any
	LastTrace        map[string]any
	DiagPage         map[string]any // formatted diagnostics (already redacted + mapped)
	BizEvents        []map[string]any
	StateExtra       map[string]any
	CompareObs       map[string]any
	CurrentObs       map[string]any
}

func (m *Manager) lastBuildRec() map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.builds) == 0 {
		return nil
	}
	return m.builds[len(m.builds)-1]
}

func (m *Manager) lastReloadRec() map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.reloads) == 0 {
		return nil
	}
	return m.reloads[len(m.reloads)-1]
}

func (m *Manager) lastTestRec() map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lastTest
}

func (m *Manager) lastTraceIDVal() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lastTraceID
}

func (m *Manager) readCandidateMeta() map[string]any {
	cand := m.Cfg.DevCandidatePath
	if cand == "" && m.Cfg.DevProjectDir != "" {
		cand = filepath.Join(m.Cfg.DevProjectDir, "dist", "bundle.js")
	}
	if cand == "" {
		return nil
	}
	b, err := os.ReadFile(cand + ".meta.json")
	if err != nil {
		return nil
	}
	var meta map[string]any
	if json.Unmarshal(b, &meta) != nil {
		return nil
	}
	return meta
}

func (m *Manager) Diagnose(ctx context.Context, opts DiagnoseOpts) (map[string]any, error) {
	if opts.BuildID != "" && len(opts.BuildID) > 100 {
		return nil, protocol.E("INVALID_ARGUMENT", "buildId too long", "")
	}
	if len(opts.TraceID) > 100 || len(opts.CompareToBuildID) > 100 {
		return nil, protocol.E("INVALID_ARGUMENT", "traceId or compareToBuildId too long", "")
	}
	includeState := opts.IncludeState != nil && *opts.IncludeState
	st, stErr := m.fetchStatus(ctx)
	healthData, healthErr := m.Caller.Call(ctx, "health", map[string]any{})

	in := diagInput{
		RequestID: RequestIDFromContext(ctx), OptTraceID: opts.TraceID, TraceID: opts.TraceID,
		OptBuildID: opts.BuildID, CompareToBuildID: opts.CompareToBuildID, IncludeState: includeState,
		DevEnabled: m.Cfg.DevEnabled, Status: st, CandidateMeta: m.readCandidateMeta(),
		LastBuild: m.lastBuildRec(), LastReload: m.lastReloadRec(), LastTest: m.lastTestRec(),
	}
	if m.Cfg.DevCandidatePath != "" {
		if cm, ok := in.CandidateMeta["buildId"].(string); ok {
			in.CandidateBuildID = cm
		}
	}
	if stErr != nil {
		in.StatusErr = redact(stErr.Error())
	}
	if healthErr == nil {
		in.Health = asMap(healthData)
	} else {
		in.HealthErr = redact(healthErr.Error())
	}

	mapFn := m.mappedStackFor(filepath.Join(m.Cfg.DevTestConfigDir, "bundle.js"))
	in.DiagPage = buildDiagnosticsPage(st, filepath.Join(m.Cfg.DevTestConfigDir, "bundle.js"), DiagnosticsOpts{Limit: 100}, "", 0, mapFn)
	in.BizEvents = formatBizEvents(st, 100)
	if opts.IncludeEvents != nil && !*opts.IncludeEvents {
		in.DiagPage = map[string]any{"items": []any{}}
		in.BizEvents = []map[string]any{}
	}
	if st != nil {
		in.CurrentObs = observationFromStatus(st)
	}
	if opts.CompareToBuildID != "" {
		in.CompareObs = m.getObservation(opts.CompareToBuildID)
	}
	if includeState && stErr == nil {
		extra := map[string]any{}
		if wl, err := m.Caller.Call(ctx, "window.list", map[string]any{"includeTitle": false}); err == nil {
			if arr, ok := wl.([]any); ok {
				wins := make([]map[string]any, 0, len(arr))
				for _, w := range arr {
					wm := asMap(w)
					if wm == nil {
						continue
					}
					wins = append(wins, map[string]any{
						"id": wm["id"], "pid": wm["pid"], "bundleId": wm["bundleId"], "frame": wm["frame"],
						"minimized": wm["minimized"], "fullscreen": wm["fullscreen"], "focused": wm["focused"],
					})
				}
				extra["windowCount"] = len(wins)
				extra["windows"] = wins
			}
		}
		if fw, err := m.Caller.Call(ctx, "window.focused", map[string]any{"includeTitle": false}); err == nil {
			if fm := asMap(fw); fm != nil {
				extra["focusedId"] = fm["id"]
			} else {
				extra["focusedId"] = nil
			}
		}
		if sc, err := m.Caller.Call(ctx, "screen.list", map[string]any{}); err == nil {
			if arr, ok := sc.([]any); ok {
				extra["screenCount"] = len(arr)
			}
		}
		in.StateExtra = extra
	}

	// Default traceId correlation: last trace/run traceId if known, else trace of recent error finding or new ID.
	if in.TraceID == "" {
		if lt := m.lastTraceIDVal(); lt != "" {
			in.TraceID = lt
		}
	}
	if in.TraceID == "" {
		in.TraceID = NewTraceID()
	}
	return diagnoseCore(in), nil
}

func formatBizEvents(st *statusPayload, limit int) []map[string]any {
	if st == nil || len(st.BizEvents) == 0 {
		return []map[string]any{}
	}
	start := 0
	if len(st.BizEvents) > limit {
		start = len(st.BizEvents) - limit
	}
	out := make([]map[string]any, 0, len(st.BizEvents)-start)
	for _, e := range st.BizEvents[start:] {
		out = append(out, map[string]any{
			"cursor": e["cursor"], "seq": e["seq"], "ts": e["ts"], "runtimeId": st.RuntimeID,
			"buildId": e["buildId"], "type": asString(e["type"]), "name": redact(asString(e["name"])),
			"data": redactData(e["data"]), "source": asString(e["source"]),
			"traceId": redact(asString(e["traceId"])),
		})
	}
	return out
}

type diagFinding struct {
	Code     string
	Status   string // confirmed | hypothesis
	Severity string // fail | degrade | info
	Stage    string
	Message  string
	Evidence []map[string]any
	Recovery []string
}

func evCursor(kind, cursor string) map[string]any {
	return map[string]any{"kind": kind, "cursor": cursor}
}

func evField(field string, val any) map[string]any {
	return map[string]any{"kind": "state", "field": field, "value": val}
}

func diagnoseCore(in diagInput) map[string]any {
	findings := []diagFinding{}
	missing := []string{}
	timeline := []map[string]any{}

	items, _ := in.DiagPage["items"].([]map[string]any)
	// DiagPage items come back as []map[string]any via helper; convert defensively from []any as well.
	if items == nil {
		if raw, ok := in.DiagPage["items"].([]any); ok {
			for _, r := range raw {
				if m, ok := r.(map[string]any); ok {
					items = append(items, m)
				}
			}
		}
	}

	traceMatchedCount := 0
	for _, it := range items {
		if in.OptTraceID != "" {
			if asString(it["traceId"]) != in.OptTraceID {
				continue
			}
			traceMatchedCount++
		}
		tl := map[string]any{"kind": "diagnostic", "cursor": it["cursor"], "ts": it["ts"], "stage": it["stage"], "level": it["level"], "message": it["message"]}
		timeline = append(timeline, tl)
	}
	if in.OptTraceID != "" && traceMatchedCount == 0 {
		missing = append(missing, "no diagnostic events found with traceId "+redact(in.OptTraceID))
	}
	for _, b := range in.BizEvents {
		if in.OptTraceID != "" && asString(b["traceId"]) != in.OptTraceID {
			continue
		}
		timeline = append(timeline, map[string]any{"kind": "event", "cursor": b["cursor"], "ts": b["ts"], "type": b["type"], "name": b["name"]})
	}
	if len(timeline) > 60 {
		timeline = timeline[len(timeline)-60:]
	}

	st := in.Status
	runningBuild := ""
	runtimeID := ""
	ready := false
	if st != nil {
		runtimeID = st.RuntimeID
		if st.BuildID != nil {
			runningBuild = *st.BuildID
		}
		ready = st.Ready
	}

	// Rule priority: restore failure > build failure > init failure > IPC > permission > deploy > callback/action > event count > unknown write > no-trigger/overflow.
	// 1. Test restore failure (highest priority for scene recovery).
	if in.LastTest != nil {
		if results := extractAttempts(in.LastTest["results"]); results != nil {
			for _, r := range results {
				if !r.Restore.Passed {
					findings = append(findings, diagFinding{
						Code: "RESTORE_FAILED", Status: "confirmed", Severity: "fail", Stage: "restore",
						Message: "test attempt " + strconv.Itoa(r.Attempt) + " failed to restore baseline state (" + strings.Join(r.Restore.Details, "; ") + ")",
						Evidence: []map[string]any{
							{"kind": "test", "runId": in.LastTest["runId"], "attempt": r.Attempt, "verdict": r.Verdict},
						},
						Recovery: []string{
							"Restore window frames/focus and test config manually from the evidence bundle state-readback.json",
							"Run hs2-pilot dev debug export --run-id " + asString(in.LastTest["runId"]) + " to preserve failure and restore evidence before retrying",
						},
					})
				}
			}
		}
	}

	// 2. Source build / typecheck failure.
	if in.LastBuild != nil {
		if ok, _ := in.LastBuild["ok"].(bool); !ok {
			stage := asStringDefault(in.LastBuild["stage"], "build")
			code := "BUILD_FAILED"
			if stage == "typecheck" {
				code = "TYPECHECK_FAILED"
			}
			evs := []map[string]any{}
			if diags, ok := in.LastBuild["diagnostics"].([]any); ok {
				for i, d := range diags {
					if i >= 5 {
						break
					}
					dm := asMap(d)
					evs = append(evs, map[string]any{
						"kind": "build_diagnostic", "buildId": in.LastBuild["buildId"],
						"file": dm["file"], "line": dm["line"], "column": dm["column"], "code": dm["code"],
					})
				}
			}
			if len(evs) == 0 {
				evs = append(evs, map[string]any{"kind": "build", "buildId": in.LastBuild["buildId"], "code": in.LastBuild["code"]})
			}
			findings = append(findings, diagFinding{
				Code: code, Status: "confirmed", Severity: "fail", Stage: "build",
				Message:  "latest candidate build failed at stage " + stage + "; old candidate and running bundle were not replaced",
				Evidence: evs,
				Recovery: []string{
					"Fix the reported TypeScript diagnostic file/line/column",
					"Rebuild with hs2-pilot dev build --entry " + asStringDefault(in.CandidateMeta["entry"], "src/bundle.ts"),
					"Do not run dev reload for the failed buildId",
				},
			})
		}
	}

	// 3. New runtime init failure.
	initFailed := (st != nil && st.Stage == "runtime_error")
	lastReloadCode := ""
	if in.LastReload != nil {
		lastReloadCode = asString(in.LastReload["code"])
		if lastReloadCode == "RUNTIME_INIT_FAILED" {
			initFailed = true
		}
	}
	if initFailed {
		evs := []map[string]any{}
		mappedAny := false
		for _, it := range items {
			if it["stage"] == "runtime_init" || it["stage"] == "runtime_error" {
				evs = append(evs, map[string]any{"kind": "diagnostic", "cursor": it["cursor"], "sourceMapped": it["sourceMapped"]})
				if sm, _ := it["sourceMapped"].(bool); sm {
					mappedAny = true
				}
			}
		}
		if len(evs) == 0 && in.LastReload != nil {
			evs = append(evs, map[string]any{"kind": "reload", "code": in.LastReload["code"], "expectedBuildId": in.LastReload["expectedBuildId"]})
		}
		msg := "test bundle initialization raised an exception"
		if !mappedAny {
			msg += " (stack positions not mapped to TypeScript source)"
			missing = append(missing, "TS source position mapping for runtime_init exception (sourceMapped=false or no source map)")
		}
		recovery := []string{"Inspect the runtime_init diagnostic stack and TypeScript source"}
		if in.LastReload != nil {
			evs = append(evs, map[string]any{"kind": "reload", "previousRestoredFromDisk": in.LastReload["previousRestoredFromDisk"], "rollbackReloadVerified": in.LastReload["rollbackReloadVerified"]})
			if rbv, _ := in.LastReload["rollbackReloadVerified"].(bool); rbv {
				recovery = append(recovery, "Previous version reload recovery is verified; fix candidate init then rebuild and reload")
			} else {
				recovery = append(recovery, "Verify previous bundle restore via dev status / dev reload; do not assume prior version is running")
			}
		} else {
			recovery = append(recovery, "Fix candidate init and rebuild; verify running buildId after reload")
		}
		findings = append(findings, diagFinding{
			Code: "RUNTIME_INIT_FAILED", Status: "confirmed", Severity: "fail", Stage: "runtime_init",
			Message: msg, Evidence: evs, Recovery: recovery,
		})
	}

	// 4. IPC unreachable: confirmed transport failure plus separate cause hypotheses.
	if in.StatusErr != "" {
		evs := []map[string]any{{"kind": "state", "field": "dev.status.error", "value": in.StatusErr}}
		rec := []string{"Run hs2-pilot doctor --json to distinguish App not running vs IPC disabled"}
		findings = append(findings, diagFinding{
			Code: "IPC_UNREACHABLE", Status: "confirmed", Severity: "degrade", Stage: "ipc",
			Message:  "dev.status cannot be fetched over hs2 IPC; runtime state cannot be verified",
			Evidence: evs, Recovery: rec,
		})
		if lastReloadCode == "IPC_UNREACHABLE" {
			findings = append(findings, diagFinding{
				Code: "IPC_STOPPED_OR_UNREACHABLE_AFTER_RELOAD", Status: "hypothesis", Severity: "degrade", Stage: "ipc",
				Message:  "IPC became unreachable during reload; likely test bundle stopped IPC (hs.ipc.stop()) or HS2 did not complete reload",
				Evidence: append(evs, map[string]any{"kind": "reload", "code": lastReloadCode, "previousRestoredFromDisk": in.LastReload["previousRestoredFromDisk"], "rollbackReloadVerified": in.LastReload["rollbackReloadVerified"]}),
				Recovery: append(rec, "If bridge recovery failed, restart Hammerspoon 2 externally with restored bundle.js on disk"),
			})
		} else {
			findings = append(findings, diagFinding{
				Code: "APP_OR_IPC_OFFLINE_CAUSE", Status: "hypothesis", Severity: "degrade", Stage: "ipc",
				Message:  "root cause could be Hammerspoon 2 app not running, IPC not started, or reload in progress; doctor needed to distinguish",
				Evidence: evs, Recovery: rec,
			})
		}
		missing = append(missing, "live dev.status and business diagnostics while IPC is unreachable")
	}

	// 5. Accessibility permission.
	if in.Health != nil {
		if ax, ok := in.Health["accessibility"].(bool); ok && !ax {
			findings = append(findings, diagFinding{
				Code: "ACCESSIBILITY_PERMISSION_MISSING", Status: "confirmed", Severity: "fail", Stage: "permission",
				Message:  "macOS Accessibility permission for Hammerspoon 2 is not granted",
				Evidence: []map[string]any{{"kind": "state", "field": "health.accessibility", "value": false}},
				Recovery: []string{"Grant Accessibility to Hammerspoon 2 in System Settings > Privacy & Security", "Re-check hs2_health before window scenarios"},
			})
		}
	}

	// 6. Build/deploy version mismatch.
	if st != nil {
		if in.OptBuildID != "" && runningBuild != in.OptBuildID {
			findings = append(findings, diagFinding{
				Code: "BUILD_NOT_LOADED", Status: "confirmed", Severity: "fail", Stage: "deploy",
				Message:  "running buildId differs from requested buildId",
				Evidence: []map[string]any{evField("stateReadback.config.buildId", runningBuild), {"kind": "candidate", "buildId": in.OptBuildID}},
				Recovery: []string{"Deploy with hs2-pilot dev reload --expected-build-id " + in.OptBuildID, "Check reload result runtimeId/buildId/ready instead of rebuilding blindly"},
			})
		} else if (lastReloadCode == "BUILD_ID_MISMATCH" || lastReloadCode == "RELOAD_TIMEOUT") && !initFailed {
			findings = append(findings, diagFinding{
				Code: "RELOAD_NOT_VERIFIED", Status: "confirmed", Severity: "fail", Stage: "deploy",
				Message:  "last reload did not verify expected buildId (" + lastReloadCode + "); running old or previous version",
				Evidence: []map[string]any{{"kind": "reload", "code": lastReloadCode, "expectedBuildId": in.LastReload["expectedBuildId"]}, evField("stateReadback.config.buildId", runningBuild)},
				Recovery: []string{"Check candidate buildId vs expectedBuildId and reload timeout", "Do not repeatedly rebuild the same source; inspect reload evidence and dev status"},
			})
		} else if in.CandidateBuildID != "" && runningBuild != "" && in.CandidateBuildID != runningBuild {
			findings = append(findings, diagFinding{
				Code: "CANDIDATE_NOT_DEPLOYED", Status: "confirmed", Severity: "degrade", Stage: "deploy",
				Message:  "candidate bundle buildId differs from running buildId (candidate was built but not deployed, or running previous version)",
				Evidence: []map[string]any{evField("stateReadback.config.candidateBuildId", in.CandidateBuildID), evField("stateReadback.config.buildId", runningBuild)},
				Recovery: []string{"If you intended to deploy, run hs2-pilot dev reload --expected-build-id " + in.CandidateBuildID, "Do not rebuild again before checking whether candidate was simply not deployed"},
			})
		}
	}

	// 7. Callback exceptions and action ineffectiveness.
	cbErrCount := 0
	evsCb := []map[string]any{}
	sourceMappedCb := false
	for _, it := range items {
		if it["stage"] == "callback" && it["level"] == "error" {
			if bid, ok := it["buildId"].(string); ok && runningBuild != "" && bid != runningBuild {
				continue // error from an older build before reload
			}
			cbErrCount++
			if cbErrCount <= 4 {
				evsCb = append(evsCb, evCursor("diagnostic", asString(it["cursor"])))
			}
			if sm, _ := it["sourceMapped"].(bool); sm {
				sourceMappedCb = true
			}
		}
	}
	if cbErrCount > 0 {
		for _, b := range in.BizEvents {
			if b["type"] == "error" && len(evsCb) < 8 {
				evsCb = append(evsCb, evCursor("event", asString(b["cursor"])))
			}
		}
		rec := []string{"Inspect the mapped TypeScript location and fix the callback"}
		if !sourceMappedCb {
			rec[0] = "Inspect callback stack positions (sourceMapped=false: check bundle.js.map deployment or raw positions)"
		}
		rec = append(rec, "Rebuild the candidate with hs2_dev_build and reload with expectedBuildId")
		findings = append(findings, diagFinding{
			Code: "CALLBACK_THROWN", Status: "confirmed", Severity: "fail", Stage: "business_callback",
			Message: "The registered callback ran and threw an exception", Evidence: evsCb, Recovery: rec,
		})
	}

	// Event fired but action/test assertion failed or window unchanged.
	if in.LastTest != nil {
		if res := extractAttempts(in.LastTest["results"]); res != nil {
			for _, r := range res {
				for _, a := range r.Assertions {
					if !a.Passed && (a.Type == "focusedWindow" || a.Type == "windowFrame" || a.Type == "applicationState") {
						evs := []map[string]any{{"kind": "test", "runId": in.LastTest["runId"], "attempt": r.Attempt, "assertion": a.Type}}
						for _, c := range a.Evidence {
							if cs, ok := c.(string); ok && strings.Contains(cs, ":") {
								evs = append(evs, evCursor("event", cs))
							}
						}
						if len(in.BizEvents) > 0 {
							findings = append(findings, diagFinding{
								Code: "CALLBACK_ACTION_FAILED", Status: "confirmed", Severity: "fail", Stage: "action",
								Message:  "business action/event occurred but target state assertion " + a.Type + " failed",
								Evidence: evs, Recovery: []string{"Check action arguments, target window identity/state, and permission findings", "Use stateReadback to verify actual window frame/focus"},
							})
						} else {
							findings = append(findings, diagFinding{
								Code: "ACTION_FAILED_WITHOUT_EVENT", Status: "hypothesis", Severity: "degrade", Stage: "action",
								Message:  "action assertion failed and matching business event is absent from retained buffer",
								Evidence: evs, Recovery: []string{"Check whether callback was triggered at all; export debug bundle and inspect dropped count"},
							})
						}
					}
					if !a.Passed && a.Type == "eventCount" {
						evs := []map[string]any{{"kind": "test", "runId": in.LastTest["runId"], "attempt": r.Attempt, "expected": a.Expected, "actual": a.Actual}}
						for _, c := range a.Evidence {
							if cs, ok := c.(string); ok && strings.Contains(cs, ":") {
								evs = append(evs, evCursor("event", cs))
							}
						}
						findings = append(findings, diagFinding{
							Code: "EVENT_COUNT_MISMATCH", Status: "confirmed", Severity: "fail", Stage: "duplicate",
							Message:  "one action produced a different number of semantic events than expected",
							Evidence: evs, Recovery: []string{"Inspect resource inventory for duplicate registration after reloads", "Check event source fields (direct vs hotkey physical) to separate duplicate action from duplicate binding"},
						})
						findings = append(findings, diagFinding{
							Code: "DUPLICATE_BINDING_OR_REPEAT_ACTION", Status: "hypothesis", Severity: "degrade", Stage: "duplicate",
							Message:  "extra events may come from repeated hotkey binding after reloads or from multiple physical/direct triggers",
							Evidence: evs, Recovery: []string{"Compare inventory triggerCount and resource IDs across reloads", "Reproduce once via hotkey-single-fire scenario with trigger source recorded"},
						})
					}
				}
			}
		}
	}

	// 8. Hotkey registered without trigger events (hypothesis only; requires isolation).
	hotkeyRegisteredNoTrigger := false
	hotkeyTotal := 0
	if st != nil {
		for _, r := range st.Resources {
			if r["kind"] == "hotkey" {
				hotkeyTotal++
				tc := toInt(r["triggerCount"], 0)
				if tc == 0 {
					hotkeyRegisteredNoTrigger = true
				}
			}
		}
	}
	if hotkeyRegisteredNoTrigger && cbErrCount == 0 {
		findings = append(findings, diagFinding{
			Code: "HOTKEY_REGISTERED_NOT_TRIGGERED", Status: "hypothesis", Severity: "degrade", Stage: "trigger",
			Message:  "a registered hotkey resource has zero triggers; cannot distinguish 'not pressed yet' from broken callback registration without trigger isolation",
			Evidence: []map[string]any{{"kind": "inventory", "hotkeyCount": hotkeyTotal}},
			Recovery: []string{"Run hs2_dev_test --scenario hotkey-single-fire (or dev test) to compare direct trigger vs physical keystroke source"},
		})
		missing = append(missing, "direct-callback vs physical-hotkey trigger isolation for hotkey with triggerCount=0")
	}

	// 9. Unknown write outcome readback (from test inconclusive or reload timeout with unverified restore).
	for _, src := range []map[string]any{in.LastTest, in.LastReload} {
		if src == nil {
			continue
		}
		if src["inconclusive"] == true || src["code"] == "OUTCOME_UNKNOWN" || src["verdict"] == VerdictInconclusive {
			findings = append(findings, diagFinding{
				Code: "WRITE_OUTCOME_UNKNOWN", Status: "confirmed", Severity: "degrade", Stage: "outcome_unknown",
				Message:  "a write operation outcome was unknown; only readback evidence can establish final state and writes must not be replayed blindly",
				Evidence: []map[string]any{{"kind": "run_or_reload", "runId": src["runId"], "code": src["code"]}, evField("stateReadback.config.buildId", runningBuild)},
				Recovery: []string{"Read back dev status / window frames first; replay a write only after confirming current state does not already match", "Export diagnostics bundle if evidence is incomplete"},
			})
		}
	}

	// 10. Ring buffer overflow.
	if st != nil && st.Dropped > 0 {
		firstCur, lastCur := any(nil), any(nil)
		if len(st.Events) > 0 {
			firstCur = st.Events[0]["cursor"]
			lastCur = st.Events[len(st.Events)-1]["cursor"]
		}
		findings = append(findings, diagFinding{
			Code: "DIAGNOSTICS_BUFFER_OVERFLOW", Status: "confirmed", Severity: "degrade", Stage: "evidence",
			Message:  "diagnostic ring buffer overflowed; evicted logs mean absence of an error in this buffer does not prove it never occurred",
			Evidence: []map[string]any{evField("diagnostics.dropped", st.Dropped), {"kind": "cursor_range", "first": firstCur, "last": lastCur}},
			Recovery: []string{"Narrow the reproduction and query diagnostics sooner with after cursors, or export evidence earlier"},
		})
		missing = append(missing, "evicted diagnostic log lines dropped by the ring buffer")
	}

	// compareToBuildId comparison (only when comparable evidence exists).
	comparison := map[string]any{}
	if in.CompareToBuildID != "" {
		comparison = compareObservations(in.CompareObs, in.CurrentObs, in.CompareToBuildID, runningBuild)
		if cmpOK, _ := comparison["comparable"].(bool); !cmpOK {
			missing = append(missing, "comparable baseline evidence for compareToBuildId "+redact(in.CompareToBuildID))
		}
	}

	// Verdict & failureStage aggregation.
	verdict := "healthy"
	failureStage := "none"
	for _, f := range findings {
		if f.Severity == "fail" && verdict != "failed" {
			verdict = "failed"
			failureStage = f.Stage
		}
	}
	if verdict != "failed" {
		// Choose failureStage for inconclusive/degraded.
		firstHypStage := ""
		firstConfDegradeStage := ""
		for _, f := range findings {
			if f.Severity != "degrade" {
				continue
			}
			if f.Status == "hypothesis" && firstHypStage == "" {
				firstHypStage = f.Stage
			}
			if f.Status == "confirmed" && firstConfDegradeStage == "" {
				firstConfDegradeStage = f.Stage
			}
		}
		if in.Status == nil || in.StatusErr != "" {
			verdict = "inconclusive"
			if firstHypStage != "" {
				failureStage = firstHypStage
			} else if firstConfDegradeStage != "" {
				failureStage = firstConfDegradeStage
			}
		} else if !ready || in.Health == nil || in.HealthErr != "" {
			verdict = "inconclusive"
			if firstConfDegradeStage != "" {
				failureStage = firstConfDegradeStage
			} else if firstHypStage != "" {
				failureStage = firstHypStage
			}
		} else if firstConfDegradeStage != "" {
			verdict = "degraded"
			failureStage = firstConfDegradeStage
		} else if firstHypStage != "" {
			verdict = "inconclusive"
			failureStage = firstHypStage
		}
	}

	// Never report inconclusive when there is a confirmed hypothesis-only signal? Spec says insufficient evidence -> inconclusive.
	// If only unknown-write outcome present, verdict should be inconclusive even when otherwise healthy.
	for _, f := range findings {
		if f.Code == "WRITE_OUTCOME_UNKNOWN" && verdict != "failed" {
			verdict = "inconclusive"
			failureStage = f.Stage
		}
	}

	stateReadback := map[string]any{
		"config": map[string]any{
			"devEnabled": in.DevEnabled, "ipcReachable": in.StatusErr == "",
			"buildId": runningBuild, "candidateBuildId": in.CandidateBuildID,
			"runtimeId": runtimeID, "ready": ready, "stage": func() any {
				if st != nil {
					return st.Stage
				}
				return nil
			}(),
		},
	}
	if st != nil {
		stateReadback["config"].(map[string]any)["dropped"] = st.Dropped
	}
	if in.Health != nil {
		stateReadback["health"] = map[string]any{
			"accessibility": in.Health["accessibility"], "ipcListening": in.Health["ipcListening"],
		}
	}
	for k, v := range in.StateExtra {
		stateReadback[k] = v
	}

	contextOut := map[string]any{
		"requestId": in.RequestID, "traceId": in.TraceID,
		"buildId": func() any {
			if runningBuild != "" {
				return runningBuild
			}
			return nil
		}(),
		"runtimeId": func() any {
			if runtimeID != "" {
				return runtimeID
			}
			return nil
		}(),
	}
	if in.OptBuildID != "" {
		contextOut["requestedBuildId"] = in.OptBuildID
	}
	if in.OptTraceID != "" {
		contextOut["filterTraceId"] = in.OptTraceID
	}
	if in.CandidateBuildID != "" {
		contextOut["candidateBuildId"] = in.CandidateBuildID
	}

	findingsOut := make([]map[string]any, 0, len(findings))
	for _, f := range findings {
		ev := f.Evidence
		if ev == nil {
			ev = []map[string]any{}
		}
		rec := f.Recovery
		if rec == nil {
			rec = []string{}
		}
		findingsOut = append(findingsOut, map[string]any{
			"code": f.Code, "status": f.Status, "message": f.Message, "evidence": ev, "recovery": rec,
		})
	}
	if timeline == nil {
		timeline = []map[string]any{}
	}
	if missing == nil {
		missing = []string{}
	}
	unhandledAsync := "unavailable"
	if st != nil && st.Capabilities != nil {
		if s, ok := st.Capabilities["unhandledAsyncErrors"].(string); ok && s != "" {
			unhandledAsync = s
		}
	}

	out := map[string]any{
		"verdict": verdict, "failureStage": failureStage, "context": contextOut,
		"findings": findingsOut, "timeline": timeline, "stateReadback": stateReadback,
		"missingEvidence": missing, "unhandledAsyncErrors": unhandledAsync,
		"generatedAt": time.Now().UTC().Format(time.RFC3339),
	}
	if len(comparison) > 0 {
		out["comparison"] = comparison
	}
	return out
}

func compareObservations(base, cur map[string]any, baseID, curID string) map[string]any {
	if base == nil || cur == nil {
		return map[string]any{"comparable": false, "reason": "baseline or current build has no recorded observation; causal attribution to code changes withheld"}
	}
	baseCounts := asMap(base["counts"])
	curCounts := asMap(cur["counts"])
	added := []map[string]any{}
	removed := []map[string]any{}
	behaviorChanges := []map[string]any{}
	kinds := map[string]bool{}
	for k := range baseCounts {
		kinds[k] = true
	}
	for k := range curCounts {
		kinds[k] = true
	}
	for k := range kinds {
		bv, cv := toInt(baseCounts[k], 0), toInt(curCounts[k], 0)
		if cv > bv {
			added = append(added, map[string]any{"kind": k, "from": bv, "to": cv})
		} else if cv < bv {
			removed = append(removed, map[string]any{"kind": k, "from": bv, "to": cv})
		}
	}
	bSig := asString(base["eventSignature"])
	cSig := asString(cur["eventSignature"])
	if bSig != cSig {
		behaviorChanges = append(behaviorChanges, map[string]any{"type": "eventSequence", "baseline": bSig, "current": cSig})
	}
	if !asMapEqual(baseCounts, curCounts) || bSig != cSig {
		behaviorChanges = append(behaviorChanges, map[string]any{"note": "observed count/sequence difference recorded; attribution to source diff requires identical scenario and trigger conditions"})
	}
	return map[string]any{
		"comparable": true, "baselineBuildId": baseID, "currentBuildId": curID,
		"added": added, "removed": removed, "behaviorChanges": behaviorChanges,
	}
}

func asMapEqual(a, b map[string]any) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if toInt(b[k], 0) != toInt(v, 0) {
			return false
		}
	}
	return true
}

func extractAttempts(v any) []AttemptResult {
	if arr, ok := v.([]AttemptResult); ok {
		return arr
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var out []AttemptResult
	if json.Unmarshal(b, &out) != nil {
		return nil
	}
	return out
}
