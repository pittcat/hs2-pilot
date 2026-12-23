package layout

import (
	"context"
	"encoding/json"
	"errors"
	"hs2-pilot/internal/protocol"
	"fmt"
	"math"
	"sync"
	"testing"
)

type fakeHS struct {
	mu          sync.Mutex
	wins        map[int]map[string]any
	screenFrame Rect
	topoFrameW  float64
	applyCalls  int
	failSecond  bool
	closedInStep2 int
	manualMove  bool
}

func winMap(id, pid int, x, y, w, h float64, sf Rect) map[string]any {
	return map[string]any{
		"id": float64(id), "pid": float64(pid), "app": "Test", "bundleId": "test.app",
		"frame": map[string]any{"x": x, "y": y, "w": w, "h": h}, "minimized": false, "fullscreen": false,
		"standard": true, "visible": true, "focused": false,
		"screen":  map[string]any{"id": 2.0, "uuid": "scr-1", "name": "Main", "frame": map[string]any{"x": sf.X, "y": sf.Y, "w": sf.W, "h": sf.H}},
		"spaceIds": []any{3.0},
	}
}

func newFakeHS() *fakeHS {
	sf := Rect{0, 30, 2000, 1000}
	f := &fakeHS{screenFrame: sf, topoFrameW: 2000, wins: map[int]map[string]any{}}
	f.wins[101] = winMap(101, 11, 0, 30, 2000, 1000, sf)
	f.wins[202] = winMap(202, 12, 100, 40, 1200, 800, sf)
	return f
}

func normJSON(v any) any {
	b, _ := json.Marshal(v)
	var out any
	_ = json.Unmarshal(b, &out)
	return out
}

func (f *fakeHS) Call(ctx context.Context, op string, rawArgs map[string]any) (any, error) {
	args := normJSON(rawArgs).(map[string]any)
	res, err := f.callInner(ctx, op, args)
	if err != nil { return nil, err }
	return normJSON(res), nil
}

func (f *fakeHS) callInner(ctx context.Context, op string, args map[string]any) (any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	sfMap := func(r Rect) map[string]any { return map[string]any{"x": r.X, "y": r.Y, "w": r.W, "h": r.H} }
	switch op {
	case "screen.list":
		fw := f.topoFrameW
		return []any{map[string]any{"uuid": "scr-1", "fullFrame": map[string]any{"x": 0.0, "y": 0.0, "w": fw, "h": 1030.0}, "frame": sfMap(f.screenFrame)}}, nil
	case "window.list":
		var out []any
		for _, w := range f.wins {
			out = append(out, w)
		}
		return out, nil
	case "windows.inspect":
		var arr []any
		for _, v := range args["ids"].([]any) {
			id := int(v.(float64))
			w := f.wins[id]
			if w == nil {
				arr = append(arr, nil)
			} else {
				arr = append(arr, w)
			}
		}
		return map[string]any{"windows": arr, "focusedId": 101.0, "focusedSpaceId": 3.0}, nil
	case "window.focused":
		return map[string]any{"focused": true, "window": winMap(101, 11, 0, 30, 100, 100, f.screenFrame)}, nil
	case "window.focus":
		return map[string]any{"accepted": true}, nil
	case "windows.applyFrames":
		f.applyCalls++
		moves := args["moves"].([]any)
		res := []any{}
		for i, mv := range moves {
			m := mv.(map[string]any)
			id := int(m["id"].(float64))
			tm := m["target"].(map[string]any)
			t := Rect{tm["x"].(float64), tm["y"].(float64), tm["w"].(float64), tm["h"].(float64)}
			w := f.wins[id]
			if w == nil || (f.closedInStep2 == id && i == 1) {
				res = append(res, map[string]any{"id": float64(id), "ok": false, "status": "window_not_found"})
				break
			}
			if f.failSecond && i == 1 {
				res = append(res, map[string]any{"id": float64(id), "ok": false, "status": "deviation", "moved": false, "target": sfMap(t)})
				break
			}
			w["frame"] = sfMap(t)
			res = append(res, map[string]any{"id": float64(id), "ok": true, "status": "applied", "moved": true, "target": sfMap(t), "actual": sfMap(t)})
		}
		return map[string]any{"results": res}, nil
	}
	return nil, fmt.Errorf("unexpected op %s", op)
}

func TestGeometryAndValidation(t *testing.T) {
	l, r, err := ComputeSplit(Rect{0, 0, 1001, 800}, 0.55)
	if err != nil || l.W != 551 || r.W != 450 || r.X != 551 || l.W+r.W != 1001 {
		t.Fatalf("bad split: %+v %+v %v", l, r, err)
	}
	for _, bad := range []float64{math.NaN(), math.Inf(1), 0.1, 0.99} {
		if _, _, err := ComputeSplit(Rect{0, 0, 100, 100}, bad); err == nil {
			t.Fatalf("ratio %v accepted", bad)
		}
	}
}

func TestSplitRestorePersistenceIdempotentAndConflict(t *testing.T) {
	dir := t.TempDir()
	f := newFakeHS()
	ctx := context.Background()
	m := &Manager{Store: Store{Dir: dir}, Caller: f}
	snap, err := m.Save(ctx, "alice", []int{101}, "")
	if err != nil || snap.Status != "pending" {
		t.Fatalf("save1: %v %+v", err, snap)
	}
	snap, err = m.Save(ctx, "alice", []int{202}, snap.ID)
	if err != nil || len(snap.Windows) != 2 || snap.OriginalFocusID != 101 {
		t.Fatalf("append: %v %+v", err, snap)
	}
	if _, err := m.Store.Load("bob", snap.ID, true); err == nil {
		t.Fatal("other principal read snapshot")
	}
	// Invalid input has zero side effects.
	beforeCalls := f.applyCalls
	if _, err := m.Split(ctx, "alice", 101, 101, 0.55, snap.ID); err == nil {
		t.Fatal("duplicate left/right accepted")
	}
	if f.applyCalls != beforeCalls {
		t.Fatal("invalid input caused writes")
	}
	if _, err := m.Split(ctx, "alice", 101, 202, 0.55, snap.ID); err != nil {
		t.Fatalf("split failed: %v", err)
	}
	dry, err := m.Restore(ctx, "alice", snap.ID, true)
	if err != nil || dry["ready"] != true || f.applyCalls < 0 {
		t.Fatalf("dry run failed: %v", err)
	}
	// Fresh manager proves persistence on disk without in-memory state.
	m2 := &Manager{Store: Store{Dir: dir}, Caller: f}
	r1, err := m2.Restore(ctx, "alice", snap.ID, false)
	if err != nil || r1["status"] != "restored" {
		t.Fatalf("restore1 failed: %v %+v", err, r1)
	}
	callsAfterFirst := f.applyCalls
	r2, err := m2.Restore(ctx, "alice", snap.ID, false)
	if err != nil || r2["alreadyRestored"] != true || f.applyCalls != callsAfterFirst {
		t.Fatalf("restore not idempotent: %v calls %d->%d", err, callsAfterFirst, f.applyCalls)
	}
	// After split, manual user move must produce CONFLICT without writes.
	if _, err := m2.Split(ctx, "alice", 101, 202, 0.55, snap.ID); err != nil {
		t.Fatal(err)
	}
	wf := f.wins[101]["frame"].(map[string]any)
	wf["x"] = float64(777)
	beforeConflict := f.applyCalls
	_, err = m2.Restore(ctx, "alice", snap.ID, false)
		if err == nil || f.applyCalls != beforeConflict {
		t.Fatalf("manual move conflict not preserved: err=%v calls=%d", err, f.applyCalls-beforeConflict)
	}
}

func TestTopologyConflictAndRollbackOnSecondFailure(t *testing.T) {
	dir := t.TempDir()
	f := newFakeHS()
	m := &Manager{Store: Store{Dir: dir}, Caller: f}
	ctx := context.Background()
	snap, _ := m.Save(ctx, "alice", []int{101, 202}, "")
	f.topoFrameW = 1800
	if _, err := m.Split(ctx, "alice", 101, 202, 0.55, snap.ID); err == nil {
		t.Fatal("topology change accepted")
	}
	f.topoFrameW = 2000
	f.failSecond = true
	_, err := m.Split(ctx, "alice", 101, 202, 0.55, snap.ID)
	if err == nil {
		t.Fatal("expected split failure")
	}
		f1 := f.wins[101]["frame"].(map[string]any)
	if f1["x"].(float64) != 0 || f1["w"].(float64) != 2000 {
		t.Fatalf("first window not rolled back: %+v", f1)
	}
}

func TestT08SecondWindowClosesAfterFirstAppliedRollsBack(t *testing.T) {
	dir := t.TempDir()
	f := newFakeHS()
	m := &Manager{Store: Store{Dir: dir}, Caller: f}
	ctx := context.Background()
	snap, err := m.Save(ctx, "alice", []int{101, 202}, "")
	if err != nil {
		t.Fatal(err)
	}
	f.closedInStep2 = 202
	_, err = m.Split(ctx, "alice", 101, 202, 0.55, snap.ID)
	if err == nil {
		t.Fatal("expected split failure when second window closes")
	}
	ce := err.(*protocol.CodedError)
	details := ce.Data
	restoredList, _ := details["restored"].([]int)
	if ce.Code != "SPLIT_ROLLED_BACK" || len(restoredList) != 1 || restoredList[0] != 101 {
		t.Fatalf("unexpected rollback report: code=%s data=%+v", ce.Code, details)
	}
	f1 := f.wins[101]["frame"].(map[string]any)
	if f1["x"].(float64) != 0 || f1["w"].(float64) != 2000 {
		t.Fatalf("first window not rolled back: %+v", f1)
	}
}

type timeoutAfterMoveCaller struct {
	inner     *fakeHS
	applyCall int
}

func (c *timeoutAfterMoveCaller) Call(ctx context.Context, op string, args map[string]any) (any, error) {
	if op == "windows.applyFrames" {
		c.applyCall++
		_, _ = c.inner.Call(ctx, op, args) // write physically executed...
		return nil, errors.New("TIMEOUT: response lost after write")
	}
	return c.inner.Call(ctx, op, args)
}

func TestT11UnknownWriteOutcomeDoesNotBlindRetry(t *testing.T) {
	dir := t.TempDir()
	f := newFakeHS()
	m := &Manager{Store: Store{Dir: dir}, Caller: f}
	snap, err := m.Save(context.Background(), "alice", []int{101, 202}, "")
	if err != nil {
		t.Fatal(err)
	}
	// Put window 202 at an expected post-split position and snapshot expected accordingly.
	m2 := &Manager{Store: Store{Dir: dir}, Caller: f}
	snap.Status = "split"
	snap.Windows[1].Expected = Rect{0, 0, 900, 800}
	f.wins[202]["frame"] = map[string]any{"x": 0.0, "y": 0.0, "w": 900.0, "h": 800.0}
	_ = m.Store.Save(snap)
	tc := &timeoutAfterMoveCaller{inner: f}
	m2.Caller = tc
	_, err = m2.Restore(context.Background(), "alice", snap.ID, false)
	if err == nil {
		t.Fatal("expected OUTCOME_UNKNOWN error")
	}
	ce := err.(*protocol.CodedError)
	if ce.Code != "OUTCOME_UNKNOWN" || tc.applyCall != 1 {
		t.Fatalf("blind retried or wrong code: %s applyCalls=%d", ce.Code, tc.applyCall)
	}
	// dryRun performs zero additional writes and reports measured state.
	callsBefore := tc.applyCall
	dry, err := m2.Restore(context.Background(), "alice", snap.ID, true)
	if err != nil || tc.applyCall != callsBefore || dry["dryRun"] != true {
		t.Fatalf("dryRun caused writes or failed: %v", err)
	}
}
