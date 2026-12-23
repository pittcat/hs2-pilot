package devcfg

import (
	"context"
	"fmt"
	"strings"
	"time"
)

func (e *scenarioEnv) stage(name string) {
	if len(e.stages) > 0 && e.stages[len(e.stages)-1] == name {
		return
	}
	e.stages = append(e.stages, name)
}

func runOneScenarioAttempt(env *scenarioEnv) (att AttemptResult) {
	att = AttemptResult{Assertions: []AssertionResult{}, Evidence: map[string]any{}, StateReadback: map[string]any{}}
	var outcome scenarioOutcome

	func() {
		defer func() {
			if r := recover(); r != nil {
				outcome = scenarioOutcome{VerdictHint: VerdictFail, Reason: fmt.Sprintf("scenario runner panic (restored scene): %v", r)}
			}
		}()

		env.stage("discover")
		disc, derr := env.callScenarioBridge(env.ctx, "discover", map[string]any{"scenario": env.spec.Name})
		if derr == nil && disc != nil {
			att.Evidence["bundleHasTestTrigger"] = disc["hasTestTrigger"]
		}

		env.stage("preflight")
		missing := []string{}
		for _, sc := range env.spec.RequiredScopes {
			if !hasScope(env.opts.Scopes, sc) {
				missing = append(missing, "scope:"+sc)
			}
		}
		st, stErr := env.m.fetchStatus(env.ctx)
		if stErr != nil || st == nil {
			missing = append(missing, "HS2 IPC dev.status reachable")
		} else {
			if !st.Ready || st.Stage == "runtime_error" {
				missing = append(missing, "ready test runtime (stage="+st.Stage+")")
			}
			// If live bundle publishes a scenario catalog, scenario must be in it.
			if len(st.ScenarioCatalog) > 0 {
				found := false
				for _, c := range st.ScenarioCatalog {
					if asString(c["name"]) == env.spec.Name {
						found = true
						break
					}
				}
				if !found {
					missing = append(missing, "scenario missing from loaded test bundle scenario catalog")
				}
			}
		}
		if needsWindowPreflight(env.spec.Name) {
			hd, herr := env.m.Caller.Call(env.ctx, "health", map[string]any{})
			if herr != nil {
				missing = append(missing, "bridge health readback")
			} else {
				hm := asMap(hd)
				if ax, ok := hm["accessibility"].(bool); ok && !ax {
					missing = append(missing, "macOS Accessibility permission for Hammerspoon 2")
				}
			}
			if _, werr := env.m.Caller.Call(env.ctx, "window.list", map[string]any{"includeTitle": false}); werr != nil {
				missing = append(missing, "window.list readback")
			}
		}

		if len(missing) > 0 {
			outcome = scenarioOutcome{VerdictHint: VerdictBlocked, Missing: missing, Reason: "scenario preconditions missing: " + strings.Join(missing, ", ")}
			return
		}
		if env.ctx.Err() != nil {
			env.cancelledOrTimedOut = true
			outcome = scenarioOutcome{VerdictHint: VerdictInconclusive, Reason: "context canceled or per-scenario timeout reached before arrange"}
			return
		}
		env.captureSeqBaseline()
		outcome = env.spec.Run(env)
	}()

	// Restore ALWAYS runs with fresh bounded context independent of canceled/expired attempt ctx.
	env.stage("restore")
	rctx, rcancel := context.WithTimeout(context.Background(), 15*time.Second)
	restore := RestoreResult{Passed: true, Details: []string{}}
	if outcome.RestoreFn != nil {
		rr := runRestoreSafely(rctx, outcome.RestoreFn)
		if !rr.Passed {
			restore.Passed = false
		}
		restore.Details = append(restore.Details, rr.Details...)
	}
	for i := len(env.cleanupFns) - 1; i >= 0; i-- {
		err := runCleanupSafely(rctx, env.cleanupFns[i])
		if err != nil {
			restore.Passed = false
			restore.Details = append(restore.Details, "cleanup failed: "+err.Error())
		} else {
			restore.Details = append(restore.Details, "resource cleanup step succeeded")
		}
	}
	rcancel()
	att.Restore = restore

	// Verdict rules (attempt-level):
	// restore failure -> fail; preflight blocked -> blocked; explicit fail hint -> fail;
	// deterministic assertion failure -> fail; cancellation/timeout/outcomeUnknown/inconclusive hint -> inconclusive; else pass.
	verdict := VerdictPass
	reason := outcome.Reason
	switch {
	case !restore.Passed:
		verdict = VerdictFail
		if reason != "" {
			reason += "; "
		}
		reason += "scene restore failed: " + strings.Join(restore.Details, "; ")
	case outcome.VerdictHint == VerdictBlocked:
		verdict = VerdictBlocked
	case outcome.VerdictHint == VerdictFail:
		verdict = VerdictFail
	default:
		anyAssertFail := false
		for _, a := range outcome.Assertions {
			if !a.Passed {
				anyAssertFail = true
				break
			}
		}
		switch {
		case anyAssertFail:
			verdict = VerdictFail
		case outcome.VerdictHint == VerdictInconclusive:
			verdict = VerdictInconclusive
		case env.ctx.Err() != nil:
			// Scenario interrupted after arrange/act by cancellation or per-scenario hard timeout: result undetermined unless already deterministic failure above.
			verdict = VerdictInconclusive
			if reason == "" {
				reason = "scenario canceled or hit per-scenario hard timeout; scene cleanup completed"
			}
		case env.outcomeUnknown:
			verdict = VerdictInconclusive
			if reason == "" {
				reason = "write operation outcome was unknown; readback performed without blind write replay"
			}
		}
	}

	if len(outcome.Assertions) == 0 && verdict == VerdictPass {
		verdict = VerdictInconclusive
		reason = "scenario produced zero business assertions"
	}

	att.Verdict = verdict
	att.Reason = reason
	att.Assertions = outcome.Assertions
	if att.Assertions == nil {
		att.Assertions = []AssertionResult{}
	}
	if outcome.StateReadback != nil {
		att.StateReadback = outcome.StateReadback
	}
	att.Stages = append([]string{}, env.stages...)
	att.Evidence["helperSpawnRetries"] = env.helperSpawnRetries

	if rb := asMap(outcome.StateReadback["runtime"]); rb != nil {
		if b, ok := rb["buildId"].(string); ok {
			att.BuildID = b
		}
		if r, ok := rb["runtimeId"].(string); ok {
			att.RuntimeID = r
		}
	}
	if len(outcome.Missing) > 0 {
		att.Evidence["missingConditions"] = outcome.Missing
	}
	if outcome.Missing == nil && verdict == VerdictBlocked {
		att.Evidence["missingConditions"] = []string{"see reason"}
	}
	if outcome.AssertionNotes != nil {
		for k, v := range outcome.AssertionNotes {
			att.Evidence[k] = v
		}
	}
	return att
}

func needsWindowPreflight(name string) bool {
	switch name {
	case "app-focus", "window-split", "layout-restore", "target-window-closed", "unknown-write-readback":
		return true
	}
	return false
}

func runRestoreSafely(ctx context.Context, fn func(context.Context) RestoreResult) (out RestoreResult) {
	out = RestoreResult{Passed: true, Details: []string{}}
	defer func() {
		if r := recover(); r != nil {
			out.Passed = false
			out.Details = append(out.Details, fmt.Sprintf("restore panic: %v", r))
		}
	}()
	return fn(ctx)
}

func runCleanupSafely(ctx context.Context, fn func(context.Context) error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("cleanup panic: %v", r)
		}
	}()
	return fn(ctx)
}
