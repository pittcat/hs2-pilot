package devcfg

import (
	"context"
	"testing"
	"time"
)

func TestStandardAssertions(t *testing.T) {
	evs := []map[string]any{
		{"cursor": "rt:1", "stage": "loaded", "level": "info", "type": "loaded"},
		{"cursor": "rt:2", "stage": "event", "level": "info", "type": "hotkey"},
	}
	if a := AssertEventCount(evs, 2); !a.Passed {
		t.Fatal("eventCount should pass")
	}
	if a := AssertEventCount(evs, 1); a.Passed || len(a.Evidence) != 2 {
		t.Fatalf("eventCount mismatch should fail with cursor evidence: %+v", a)
	}
	if a := AssertEventOrder(evs, "stage", []string{"loaded", "event"}); !a.Passed {
		t.Fatal("eventOrder subsequence should pass")
	}
	if a := AssertEventOrder(evs, "stage", []string{"event", "loaded"}); a.Passed {
		t.Fatal("eventOrder reversed should fail")
	}
	if a := AssertNoDiagnostic(evs, nil, nil); !a.Passed || len(a.Evidence) == 0 {
		t.Fatalf("noDiagnostic positive should pass with evidence: %+v", a)
	}
	errEvs := append(evs, map[string]any{"cursor": "rt:3", "stage": "callback", "level": "error"})
	if a := AssertNoDiagnostic(errEvs, []string{"callback"}, []string{"error"}); a.Passed || len(a.Evidence) != 1 {
		t.Fatalf("noDiagnostic should find callback error cursor: %+v", a)
	}
	inv := map[string]any{"counts": map[string]int{"hotkey": 1, "watcher": 0}}
	if a := AssertInventoryCount(inv, "hotkey", 1); !a.Passed {
		t.Fatal("inventoryCount should pass")
	}
	if a := AssertInventoryCount(inv, "hotkey", 2); a.Passed {
		t.Fatal("inventoryCount wrong expected should fail")
	}
	if a := AssertFocusedWindow(42, 42); !a.Passed {
		t.Fatal("focusedWindow pass failed")
	}
	if a := AssertFocusedWindow(nil, 42); a.Passed {
		t.Fatal("focusedWindow nil must fail")
	}

	wins := []map[string]any{{"id": 7, "frame": map[string]any{"x": 10.0, "y": 20.0, "w": 500.0, "h": 400.0}, "screen": map[string]any{"uuid": "scr-1"}}}
	if a := AssertWindowFrame(wins, 7, RectSpec{10, 20, 500, 400}, 2, "scr-1"); !a.Passed {
		t.Fatalf("windowFrame exact should pass: %+v", a)
	}
	winsTol := []map[string]any{{"id": 7, "frame": map[string]any{"x": 11.5, "y": 20.0, "w": 500.0, "h": 400.0}, "screen": map[string]any{"uuid": "scr-1"}}}
	if a := AssertWindowFrame(winsTol, 7, RectSpec{10, 20, 500, 400}, 2, "scr-1"); !a.Passed {
		t.Fatalf("windowFrame within tolerance should pass: %+v", a)
	}
	if a := AssertWindowFrame(winsTol, 7, RectSpec{10, 20, 500, 400}, 1, "scr-1"); a.Passed {
		t.Fatal("windowFrame outside tolerance should fail")
	}
	if a := AssertWindowFrame(wins, 7, RectSpec{10, 20, 500, 400}, 2, "other-screen"); a.Passed {
		t.Fatal("windowFrame screen change must fail")
	}

	if a := AssertApplicationState(map[string]any{"running": true, "pid": float64(123)}, map[string]any{"running": true, "pid": 123}); !a.Passed {
		// Note jsonEqual marshals float64(123) and int 123 both to "123" -> should pass.
		t.Fatalf("applicationState numeric JSON equality failed: %+v", a)
	}
	if a := AssertApplicationState(map[string]any{"running": false}, map[string]any{"running": true}); a.Passed {
		t.Fatal("applicationState mismatch must fail")
	}

	vStatus := map[string]any{"buildId": "b-1", "runtimeId": "rt-2", "ready": true}
	if a := AssertVersionLoaded(vStatus, "b-1", "rt-2", "rt-1"); !a.Passed {
		t.Fatal("versionLoaded should pass")
	}
	if a := AssertVersionLoaded(vStatus, "b-1", "", "rt-2"); a.Passed {
		t.Fatal("versionLoaded must reject unchanged baseline runtime when different required")
	}

	before := map[string]any{"buildId": "b-1", "focus": 5}
	if a := AssertUnchangedState(before, map[string]any{"buildId": "b-1", "focus": 5}, nil); !a.Passed {
		t.Fatal("unchangedState should pass")
	}
	if a := AssertUnchangedState(before, map[string]any{"buildId": "b-2", "focus": 5}, nil); a.Passed || len(a.Evidence) != 1 {
		t.Fatalf("unchangedState should report changed key: %+v", a)
	}
	if a := AssertRestoredState(RestoreResult{Passed: false, Details: []string{"window 7 mismatch"}}); a.Passed {
		t.Fatal("restoredState must fail when restore failed")
	}
}

func TestEventuallyBoundedWait(t *testing.T) {
	calls := 0
	start := time.Now()
	res := Eventually(context.Background(), 2*time.Second, 10*time.Millisecond, func() (AssertionResult, bool) {
		calls++
		r := AssertionResult{Type: "eventCount", Passed: calls >= 3, Actual: calls}
		return r, r.Passed
	})
	if !res.Passed || calls < 3 {
		t.Fatalf("eventually did not poll until success: %+v calls=%d", res, calls)
	}
	start = time.Now()
	timeoutRes := Eventually(context.Background(), 60*time.Millisecond, 10*time.Millisecond, func() (AssertionResult, bool) {
		return AssertionResult{Type: "eventCount", Passed: false, Actual: 0}, false
	})
	if timeoutRes.Passed || time.Since(start) > 500*time.Millisecond {
		t.Fatalf("eventually should time out quickly and mark failed: %+v", timeoutRes)
	}
	// Cancel mid-wait.
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	cRes := Eventually(ctx, 2*time.Second, 10*time.Millisecond, func() (AssertionResult, bool) {
		return AssertionResult{Type: "eventCount", Passed: false}, false
	})
	if cRes.Passed {
		t.Fatal("canceled eventually must not report pass")
	}
}
