package devcfg

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"time"
)

type RectSpec struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	}
	return 0, false
}

func jsonEqual(a, b any) bool {
	ab, _ := json.Marshal(a)
	bb, _ := json.Marshal(b)
	return string(ab) == string(bb)
}

func cursorsOf(events []map[string]any, maxN int) []any {
	out := []any{}
	for i, e := range events {
		if maxN > 0 && i >= maxN {
			break
		}
		if c := asString(e["cursor"]); c != "" {
			out = append(out, c)
		}
	}
	return out
}

func AssertEventCount(events []map[string]any, expected int) AssertionResult {
	actual := len(events)
	return AssertionResult{
		Type: "eventCount", Passed: actual == expected, Expected: expected, Actual: actual,
		Evidence: cursorsOf(events, 20),
	}
}

func AssertEventOrder(events []map[string]any, field string, expected []string) AssertionResult {
	if field == "" {
		field = "stage"
	}
	matchedLabels := []string{}
	matchedCursors := []any{}
	pos := 0
	for _, e := range events {
		if pos >= len(expected) {
			break
		}
		if asString(e[field]) == expected[pos] {
			matchedLabels = append(matchedLabels, expected[pos])
			matchedCursors = append(matchedCursors, e["cursor"])
			pos++
		}
	}
	passed := len(expected) == 0 || len(matchedLabels) == len(expected)
	if matchedCursors == nil {
		matchedCursors = []any{}
	}
	return AssertionResult{
		Type: "eventOrder", Passed: passed, Expected: expected, Actual: matchedLabels,
		Evidence: matchedCursors,
	}
}

func AssertNoDiagnostic(events []map[string]any, stages, levels []string) AssertionResult {
	if len(levels) == 0 {
		levels = []string{"error", "warn"}
	}
	lvlSet := map[string]bool{}
	for _, l := range levels {
		lvlSet[l] = true
	}
	stageSet := map[string]bool{}
	for _, s := range stages {
		stageSet[s] = true
	}
	var offenders []map[string]any
	for _, e := range events {
		if !lvlSet[stringsLower(asString(e["level"]))] {
			continue
		}
		if len(stageSet) > 0 && !stageSet[asString(e["stage"])] {
			continue
		}
		offenders = append(offenders, e)
	}
	ev := cursorsOf(offenders, 20)
	if len(ev) == 0 {
		// Positive evidence: bounded cursor window examined, not a bare "no error" claim.
		if len(events) > 0 {
			ev = append(ev, map[string]any{"kind": "cursor_range", "first": events[0]["cursor"], "last": events[len(events)-1]["cursor"], "count": len(events)})
		} else {
			ev = append(ev, map[string]any{"kind": "cursor_range", "count": 0})
		}
	}
	return AssertionResult{
		Type: "noDiagnostic", Passed: len(offenders) == 0, Expected: 0, Actual: len(offenders), Evidence: ev,
	}
}

func AssertInventoryCount(inv map[string]any, kind string, expected int) AssertionResult {
	actual := 0
	if counts, ok := inv["counts"].(map[string]int); ok {
		actual = counts[kind]
	} else if counts, ok := inv["counts"].(map[string]any); ok {
		actual = toInt(counts[kind], 0)
	} else if res, ok := inv["resources"].([]map[string]any); ok {
		for _, r := range res {
			if asString(r["kind"]) == kind {
				if a, ok := r["active"].(bool); ok && a {
					actual++
				}
			}
		}
	}
	return AssertionResult{
		Type: "inventoryCount", Passed: actual == expected, Expected: expected, Actual: actual,
		Evidence: []any{map[string]any{"kind": "inventory", "field": "counts." + kind, "actual": actual}},
	}
}

func AssertFocusedWindow(actualFocused any, expectedID int) AssertionResult {
	var actualVal any = nil
	if actualFocused != nil {
		actualVal = toInt(actualFocused, -1)
	}
	passed := actualVal != nil && actualVal.(int) == expectedID
	return AssertionResult{
		Type: "focusedWindow", Passed: passed, Expected: expectedID, Actual: actualVal,
		Evidence: []any{map[string]any{"kind": "state", "field": "focusedWindowId", "value": actualVal}},
	}
}

func AssertWindowFrame(wins []map[string]any, id int, expected RectSpec, tolerance float64, screenUUID string) AssertionResult {
	if tolerance < 0 {
		tolerance = 0
	}
	var target map[string]any
	for _, w := range wins {
		if toInt(w["id"], -1) == id {
			target = w
			break
		}
	}
	actualOut := map[string]any{"found": target != nil}
	passed := target != nil
	maxDev := float64(0)
	if target != nil {
		fm, _ := target["frame"].(map[string]any)
		dx, dy, dw, dh := 0.0, 0.0, 0.0, 0.0
		if fm != nil {
			x, _ := toFloat(fm["x"])
			y, _ := toFloat(fm["y"])
			w, _ := toFloat(fm["w"])
			h, _ := toFloat(fm["h"])
			dx, dy, dw, dh = math.Abs(x-expected.X), math.Abs(y-expected.Y), math.Abs(w-expected.W), math.Abs(h-expected.H)
			actualOut["frame"] = map[string]any{"x": x, "y": y, "w": w, "h": h}
		} else {
			passed = false
		}
		maxDev = math.Max(math.Max(dx, dy), math.Max(dw, dh))
		actualOut["maxDeviation"] = maxDev
		if maxDev > tolerance {
			passed = false
		}
		actualScreenUUID := ""
		if sm, ok := target["screen"].(map[string]any); ok {
			actualScreenUUID = asString(sm["uuid"])
		}
		if actualScreenUUID == "" {
			actualScreenUUID = asString(target["screenUuid"])
		}
		actualOut["screenUuid"] = actualScreenUUID
		if screenUUID != "" && actualScreenUUID != screenUUID {
			passed = false
			actualOut["screenMismatch"] = true
		}
	}
	return AssertionResult{
		Type: "windowFrame", Passed: passed,
		Expected: map[string]any{"x": expected.X, "y": expected.Y, "w": expected.W, "h": expected.H, "tolerance": tolerance, "screenUuid": screenUUID},
		Actual:   actualOut,
		Evidence: []any{map[string]any{"kind": "window", "id": id, "maxDeviation": maxDev}},
	}
}

func AssertApplicationState(actual, expected map[string]any) AssertionResult {
	var mismatches []string
	ev := []any{}
	for k, expV := range expected {
		actV := actual[k]
		if !jsonEqual(actV, expV) {
			mismatches = append(mismatches, k)
			ev = append(ev, map[string]any{"kind": "state", "field": k, "actual": actV, "expected": expV})
		}
	}
	if len(ev) == 0 {
		ev = append(ev, map[string]any{"kind": "state", "checkedKeys": len(expected)})
	}
	return AssertionResult{
		Type: "applicationState", Passed: len(mismatches) == 0, Expected: expected, Actual: mismatches, Evidence: ev,
	}
}

func AssertVersionLoaded(status map[string]any, expectedBuildID, expectedRuntimeID, baselineRuntimeID string) AssertionResult {
	ready, _ := status["ready"].(bool)
	bid := asString(status["buildId"])
	rid := asString(status["runtimeId"])
	passed := ready
	if expectedBuildID != "" && bid != expectedBuildID {
		passed = false
	}
	if expectedRuntimeID != "" && rid != expectedRuntimeID {
		passed = false
	}
	if baselineRuntimeID != "" && rid == baselineRuntimeID {
		passed = false
	}
	return AssertionResult{
		Type: "versionLoaded", Passed: passed,
		Expected: map[string]any{"buildId": expectedBuildID, "runtimeId": expectedRuntimeID, "differentFromRuntime": baselineRuntimeID, "ready": true},
		Actual:   map[string]any{"buildId": bid, "runtimeId": rid, "ready": ready},
		Evidence: []any{
			map[string]any{"kind": "state", "field": "runtime.buildId", "value": bid},
			map[string]any{"kind": "state", "field": "runtime.runtimeId", "value": rid},
			map[string]any{"kind": "state", "field": "runtime.ready", "value": ready},
		},
	}
}

func AssertUnchangedState(before, after map[string]any, keys []string) AssertionResult {
	if keys == nil {
		keys = make([]string, 0, len(before))
		for k := range before {
			keys = append(keys, k)
		}
	}
	changed := []string{}
	for _, k := range keys {
		if !jsonEqual(before[k], after[k]) {
			changed = append(changed, k)
		}
	}
	passed := len(changed) == 0
	ev := []any{}
	for _, k := range changed {
		ev = append(ev, map[string]any{"kind": "state", "field": k, "before": before[k], "after": after[k]})
	}
	if len(ev) == 0 {
		for _, k := range keys {
			ev = append(ev, map[string]any{"kind": "state", "field": k, "unchanged": true})
		}
	}
	return AssertionResult{
		Type: "unchangedState", Passed: passed, Expected: "unchanged", Actual: changed, Evidence: ev,
	}
}

func AssertRestoredState(restore RestoreResult) AssertionResult {
	ev := []any{}
	for _, d := range restore.Details {
		ev = append(ev, map[string]any{"kind": "restore", "detail": d})
	}
	if len(ev) == 0 {
		ev = append(ev, map[string]any{"kind": "restore", "passed": restore.Passed})
	}
	return AssertionResult{
		Type: "restoredState", Passed: restore.Passed, Expected: true, Actual: restore.Passed, Evidence: ev,
	}
}

func stringsLower(s string) string { return lowerASCII(s) }

func lowerASCII(s string) string {
	b := []byte(s)
	for i := range b {
		if b[i] >= 'A' && b[i] <= 'Z' {
			b[i] += 'a' - 'A'
		}
	}
	return string(b)
}

// Eventually polls cond with bounded timeout and interval until cond reports done or budget expires.
// Always returns the last observed assertion result; on timeout/ctx-cancel marks Passed=false unless cond already done.
func Eventually(ctx context.Context, timeout, interval time.Duration, cond func() (AssertionResult, bool)) AssertionResult {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	if interval <= 0 {
		interval = 100 * time.Millisecond
	}
	deadline := time.Now().Add(timeout)
	for {
		res, done := cond()
		if done {
			return res
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			res.Passed = false
			if res.Message != "" {
				res.Message += "; "
			}
			if ctx.Err() != nil {
				res.Message += "eventually interrupted by context cancellation/timeout"
			} else {
				res.Message += fmt.Sprintf("eventually timed out after %s without satisfying condition", timeout)
			}
			return res
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			res.Passed = false
			res.Message += "; context canceled during eventually wait"
			return res
		case <-timer.C:
		}
	}
}
