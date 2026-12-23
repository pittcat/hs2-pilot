package layout

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"time"

	"hs2-pilot/internal/protocol"
)

type Caller interface {
	Call(ctx context.Context, op string, args map[string]any) (any, error)
}

type Manager struct {
	Store            Store
	Caller           Caller
	BrowserBundleIDs []string
	Now              func() time.Time
}

type winInfo struct {
	ID         int
	PID        int
	App        string
	BundleID   string
	Frame      Rect
	HasFrame   bool
	ScreenUUID string
	ScreenFrame Rect
	Minimized  bool
	Fullscreen bool
	Standard   bool
	SpaceIDs   []int
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func asSlice(v any) []any {
	s, _ := v.([]any)
	return s
}

func numInt(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	}
	return 0
}

func parseWin(m map[string]any) winInfo {
	w := winInfo{
		ID:         numInt(m["id"]),
		PID:        numInt(m["pid"]),
		Minimized:  m["minimized"] == true,
		Fullscreen: m["fullscreen"] == true,
		Standard:   m["standard"] == true,
	}
	w.App, _ = m["app"].(string)
	w.BundleID, _ = m["bundleId"].(string)
	if fm := asMap(m["frame"]); fm != nil {
		w.Frame, _ = rectFromMap(fm)
		w.HasFrame = true
	}
	if sm := asMap(m["screen"]); sm != nil {
		w.ScreenUUID, _ = sm["uuid"].(string)
		w.ScreenFrame, _ = rectFromMap(asMap(sm["frame"]))
	}
	for _, s := range asSlice(m["spaceIds"]) {
		w.SpaceIDs = append(w.SpaceIDs, numInt(s))
	}
	return w
}

func (m *Manager) screens(ctx context.Context) ([]map[string]any, error) {
	res, err := m.Caller.Call(ctx, "screen.list", map[string]any{})
	if err != nil {
		return nil, err
	}
	var out []map[string]any
	for _, v := range asSlice(res) {
		if mm := asMap(v); mm != nil {
			out = append(out, mm)
		}
	}
	return out, nil
}

func (m *Manager) inspect(ctx context.Context, ids []int) (map[int]*winInfo, int, int, error) {
	rawIDs := make([]any, len(ids))
	for i, id := range ids {
		rawIDs[i] = id
	}
	res, err := m.Caller.Call(ctx, "windows.inspect", map[string]any{"ids": rawIDs})
	if err != nil {
		return nil, 0, 0, err
	}
	rm := asMap(res)
	out := map[int]*winInfo{}
	arr := asSlice(rm["windows"])
	for i, id := range ids {
		if i < len(arr) {
			if mm := asMap(arr[i]); mm != nil {
				w := parseWin(mm)
				out[id] = &w
			}
		}
	}
	return out, numInt(rm["focusedId"]), numInt(rm["focusedSpaceId"]), nil
}

func (m *Manager) browserCandidates(ctx context.Context) map[string]Candidate {
	out := map[string]Candidate{}
	res, err := m.Caller.Call(ctx, "window.list", map[string]any{"includeTitle": false})
	if err != nil {
		return out
	}
	allow := map[string]bool{}
	for _, b := range m.BrowserBundleIDs {
		allow[b] = true
	}
	for _, v := range asSlice(res) {
		mm := asMap(v)
		if mm == nil {
			continue
		}
		bid, _ := mm["bundleId"].(string)
		if len(allow) > 0 && !allow[bid] {
			continue
		}
		w := parseWin(mm)
		if w.HasFrame {
			out[strconv.Itoa(w.ID)] = Candidate{ID: w.ID, PID: w.PID, BundleID: w.BundleID, Frame: w.Frame}
		}
	}
	return out
}

func (m *Manager) Save(ctx context.Context, principal string, windowIDs []int, snapshotID string) (*Snapshot, error) {
	if len(windowIDs) < 1 || len(windowIDs) > 2 {
		return nil, protocol.E("INVALID_ARGUMENT", "windowIds must have 1 or 2 items", "")
	}
	seen := map[int]bool{}
	for _, id := range windowIDs {
		if id <= 0 || seen[id] {
			return nil, protocol.E("INVALID_ARGUMENT", "windowIds must be positive and distinct", "")
		}
		seen[id] = true
	}
	wins, focusedID, _, err := m.inspect(ctx, windowIDs)
	if err != nil {
		return nil, err
	}
	for _, id := range windowIDs {
		w := wins[id]
		if w == nil {
			return nil, protocol.E("WINDOW_NOT_FOUND", fmt.Sprintf("window %d not found", id), "list current windows and retry")
		}
		if !w.HasFrame {
			return nil, protocol.E("WINDOW_STATE_INVALID", fmt.Sprintf("window %d has no frame", id), "")
		}
	}
	if snapshotID == "" {
		snapshotID = NewSnapshotID()
		if _, lerr := m.Store.Load(principal, snapshotID, false); lerr == nil {
			return nil, protocol.E("SNAPSHOT_EXISTS", "snapshot ID collision", "")
		}
	}
	screens, err := m.screens(ctx)
	if err != nil {
		return nil, err
	}
	cands := m.browserCandidates(ctx)
	now := m.now()

	if old, lerr := m.Store.Load(principal, snapshotID, true); lerr == nil {
		if old.Status != "pending" && len(old.Windows) != 2 {
			return nil, protocol.E("INVALID_ARGUMENT", "snapshot cannot be extended in its current state", "")
		}
		topo := topologyDigest(screens)
		if topo != old.TopologyHash {
			return nil, protocol.E("CONFLICT", "display topology changed since snapshot", "save a fresh snapshot")
		}
		byID := map[int]WindowRecord{}
		for _, wr := range old.Windows {
			byID[wr.ID] = wr
		}
		for _, id := range windowIDs {
			if _, exists := byID[id]; exists {
				continue
			}
			w := wins[id]
			rec := WindowRecord{ID: id, PID: w.PID, App: w.App, BundleID: w.BundleID, Original: w.Frame, Expected: w.Frame}
			if c, ok := old.Candidates[strconv.Itoa(id)]; ok && c.PID == w.PID {
				rec.Original = c.Frame
				rec.Expected = w.Frame
			}
			old.Windows = append(old.Windows, rec)
		}
		if len(old.Windows) > 2 {
			return nil, protocol.E("INVALID_ARGUMENT", "snapshot already contains two windows", "")
		}
		sort.Slice(old.Windows, func(i, j int) bool { return old.Windows[i].ID < old.Windows[j].ID })
		for k, c := range cands {
			if _, ok := old.Candidates[k]; !ok {
				if old.Candidates == nil {
					old.Candidates = map[string]Candidate{}
				}
				old.Candidates[k] = c
			}
		}
		old.Status = "pending"
		if len(old.Windows) == 2 {
			old.Status = "saved"
		}
		old.History = appendHistory(old.History, HistoryEntry{At: now, Action: "append", Detail: map[string]any{"windowIds": windowIDs}})
		if err := m.Store.Save(old); err != nil {
			return nil, err
		}
		return old, nil
	} else if ce, ok := lerr.(*protocol.CodedError); ok && ce.Code != "SNAPSHOT_NOT_FOUND" {
		return nil, lerr
	}

	snap := &Snapshot{
		Version:         1,
		ID:              snapshotID,
		Principal:       principal,
		CreatedAt:       now,
		ExpiresAt:       now.Add(24 * time.Hour),
		Status:          "pending",
		OriginalFocusID: focusedID,
		TopologyHash:    topologyDigest(screens),
		Candidates:      cands,
	}
	if snap.OriginalFocusID == 0 {
		snap.OriginalFocusID = windowIDs[0]
	}
	first := wins[windowIDs[0]]
	snap.ScreenUUID = first.ScreenUUID
	snap.UsableFrame = first.ScreenFrame
	for _, id := range windowIDs {
		w := wins[id]
		snap.Windows = append(snap.Windows, WindowRecord{ID: id, PID: w.PID, App: w.App, BundleID: w.BundleID, Original: w.Frame, Expected: w.Frame})
	}
	sort.Slice(snap.Windows, func(i, j int) bool { return snap.Windows[i].ID < snap.Windows[j].ID })
	if len(snap.Windows) == 2 {
		snap.Status = "saved"
	}
	snap.History = appendHistory(snap.History, HistoryEntry{At: now, Action: "save", Detail: map[string]any{"windowIds": windowIDs}})
	if err := m.Store.Save(snap); err != nil {
		return nil, err
	}
	return snap, nil
}

func appendHistory(h []HistoryEntry, e HistoryEntry) []HistoryEntry {
	h = append(h, e)
	if len(h) > 50 {
		h = h[len(h)-50:]
	}
	return h
}

func (m *Manager) checkCommon(ctx context.Context, snap *Snapshot, ids []int) (map[int]*winInfo, int, error) {
	screens, err := m.screens(ctx)
	if err != nil {
		return nil, 0, err
	}
	if topologyDigest(screens) != snap.TopologyHash {
		return nil, 0, protocol.E("CONFLICT", "display topology changed since snapshot", "save a fresh snapshot")
	}
	wins, focusedID, focusedSpaceID, err := m.inspect(ctx, ids)
	if err != nil {
		return nil, 0, err
	}
	for _, id := range ids {
		w := wins[id]
		if w == nil {
			return nil, 0, protocol.E("WINDOW_NOT_FOUND", fmt.Sprintf("window %d is closed", id), "inspect remaining windows")
		}
		var expectedPID int
		for _, r := range snap.Windows {
			if r.ID == id {
				expectedPID = r.PID
			}
		}
		if expectedPID != 0 && w.PID != expectedPID {
			return nil, 0, protocol.E("WINDOW_IDENTITY_MISMATCH", fmt.Sprintf("window %d pid changed", id), "")
		}
		if !w.Standard || w.Minimized || w.Fullscreen || !w.HasFrame {
			return nil, 0, protocol.E("WINDOW_STATE_INVALID", fmt.Sprintf("window %d is not a normal movable window", id), "unminimize or exit fullscreen first")
		}
		if w.ScreenUUID == "" || (snap.ScreenUUID != "" && w.ScreenUUID != snap.ScreenUUID) {
			return nil, 0, protocol.E("CONFLICT", fmt.Sprintf("window %d moved to a different screen", id), "move window back or save a new snapshot")
		}
		if focusedSpaceID != 0 && len(w.SpaceIDs) > 0 && id != focusedID {
			onCurrent := false
			for _, sp := range w.SpaceIDs {
				if sp == focusedSpaceID {
					onCurrent = true
				}
			}
			if !onCurrent {
				return nil, 0, protocol.E("CONFLICT", fmt.Sprintf("window %d is on another Space", id), "switch to the window's Space")
			}
		}
	}
	return wins, focusedID, nil
}

func recordFor(snap *Snapshot, id int) WindowRecord {
	for _, r := range snap.Windows {
		if r.ID == id {
			return r
		}
	}
	return WindowRecord{}
}

func (m *Manager) applyMoves(ctx context.Context, moves []map[string]any) ([]map[string]any, error) {
	if len(moves) == 0 {
		return nil, nil
	}
	res, err := m.Caller.Call(ctx, "windows.applyFrames", map[string]any{"moves": moves, "tolerance": Tolerance})
	if err != nil {
		return nil, err
	}
	rm := asMap(res)
	var out []map[string]any
	for _, v := range asSlice(rm["results"]) {
		if mm := asMap(v); mm != nil {
			out = append(out, mm)
		}
	}
	return out, nil
}

func (m *Manager) focus(ctx context.Context, id int) error {
	_, err := m.Caller.Call(ctx, "window.focus", map[string]any{"id": id})
	return err
}

func (m *Manager) Split(ctx context.Context, principal string, leftID, rightID int, ratio float64, snapshotID string) (map[string]any, error) {
	if leftID <= 0 || rightID <= 0 || leftID == rightID {
		return nil, protocol.E("INVALID_ARGUMENT", "leftId and rightId must be distinct positive integers", "")
	}
	if ratio == 0 {
		ratio = 0.55
	}
	if err := ValidateRatio(ratio); err != nil {
		return nil, err
	}
	snap, err := m.Store.Load(principal, snapshotID, true)
	if err != nil {
		return nil, err
	}
	if len(snap.Windows) != 2 {
		return nil, protocol.E("SNAPSHOT_INCOMPLETE", "snapshot needs both target windows before split", "append the second window with layout save")
	}
	if !((snap.Windows[0].ID == leftID && snap.Windows[1].ID == rightID) || (snap.Windows[0].ID == rightID && snap.Windows[1].ID == leftID)) {
		return nil, protocol.E("SNAPSHOT_MISMATCH", "leftId and rightId do not match the snapshot windows", "")
	}
	wins, _, err := m.checkCommon(ctx, snap, []int{leftID, rightID})
	if err != nil {
		return nil, err
	}
	left := wins[leftID]
	right := wins[rightID]
	if left.ScreenUUID != right.ScreenUUID {
		return nil, protocol.E("CONFLICT", "target windows are on different screens", "")
	}
	for _, w := range []*winInfo{left, right} {
		exp := recordFor(snap, w.ID).Expected
		if !Close(w.Frame, exp, Tolerance) {
			return nil, protocol.E("CONFLICT", fmt.Sprintf("window %d frame differs from snapshot state", w.ID), "restore or save a new snapshot before splitting")
		}
	}
	leftTarget, rightTarget, err := ComputeSplit(left.ScreenFrame, ratio)
	if err != nil {
		return nil, err
	}
	moves := []map[string]any{
		{"id": leftID, "pid": left.PID, "target": rectMap(leftTarget), "expected": rectMap(left.Frame), "screenUuid": left.ScreenUUID},
		{"id": rightID, "pid": right.PID, "target": rectMap(rightTarget), "expected": rectMap(right.Frame), "screenUuid": right.ScreenUUID},
	}
	results, applyErr := m.applyMoves(ctx, moves)
	failed := applyErr != nil || len(results) != 2
	appliedIDs := []int{}
	restoredIDs := []int{}
	failedItems := []map[string]any{}
	if applyErr != nil {
		failedItems = append(failedItems, map[string]any{"error": applyErr.Error()})
	}
	if !failed {
		for _, r := range results {
			id := numInt(r["id"])
			if r["ok"] == true && r["status"] == "applied" || r["status"] == "already_at_target" {
				appliedIDs = append(appliedIDs, id)
			} else {
				failed = true
				failedItems = append(failedItems, r)
				if r["moved"] == true || r["status"] == "deviation" {
					appliedIDs = append(appliedIDs, id)
				}
			}
		}
	}
	if failed {
		currentWins, _, _, _ := m.inspect(ctx, []int{leftID, rightID})
		rollback := []map[string]any{}
		conflicts := []int{}
		for _, id := range appliedIDs {
			cw := currentWins[id]
			if cw == nil {
				continue
			}
			orig := recordFor(snap, id).Original
			if Close(cw.Frame, orig, Tolerance) {
				continue
			}
			// Roll back only windows still near the frame we attempted to set.
			nearTarget := false
			for _, r := range results {
				if numInt(r["id"]) == id {
					if tm := asMap(r["target"]); tm != nil {
						tr, _ := rectFromMap(tm)
						nearTarget = Close(cw.Frame, tr, 8)
					}
				}
			}
			if !nearTarget {
				conflicts = append(conflicts, id)
				continue
			}
			rollback = append(rollback, map[string]any{"id": id, "pid": cw.PID, "target": rectMap(orig), "expected": rectMap(cw.Frame), "screenUuid": cw.ScreenUUID})
		}
		if len(rollback) > 0 {
			_, _ = m.applyMoves(ctx, rollback)
			time.Sleep(100 * time.Millisecond)
			after, _, _, _ := m.inspect(ctx, []int{leftID, rightID})
			for _, rm := range rollback {
				id := numInt(rm["id"])
				orig := recordFor(snap, id).Original
				if after[id] != nil && Close(after[id].Frame, orig, Tolerance) {
					restoredIDs = append(restoredIDs, id)
					for i := range snap.Windows {
						if snap.Windows[i].ID == id {
							snap.Windows[i].Expected = orig
						}
					}
				} else {
					failedItems = append(failedItems, map[string]any{"id": id, "rollback": "failed"})
				}
			}
		}
		snap.Status = "failed"
		snap.History = appendHistory(snap.History, HistoryEntry{At: m.now(), Action: "split_failed", Detail: map[string]any{"applied": appliedIDs, "restored": restoredIDs}})
		_ = m.Store.Save(snap)
		code := "SPLIT_ROLLED_BACK"
		for _, fi := range failedItems {
			if fi["status"] == "deviation" {
				code = "GEOMETRY_DEVIATION"
			}
		}
		if len(conflicts) > 0 {
			code = "CONFLICT"
		}
		return nil, &protocol.CodedError{Code: code, Message: "split did not complete; rollback attempted", Data: map[string]any{"applied": appliedIDs, "restored": restoredIDs, "failed": failedItems, "conflicts": conflicts}}
	}

	snap.Status = "split"
	for i := range snap.Windows {
		if snap.Windows[i].ID == leftID {
			snap.Windows[i].Expected = leftTarget
		} else if snap.Windows[i].ID == rightID {
			snap.Windows[i].Expected = rightTarget
		}
	}
	_ = m.focus(ctx, leftID)
	time.Sleep(250 * time.Millisecond)
	finalWins, focusedID, _, ferr := m.inspect(ctx, []int{leftID, rightID})
	if ferr != nil || finalWins[leftID] == nil || finalWins[rightID] == nil {
		return nil, protocol.E("OUTCOME_UNKNOWN", "post-split readback did not confirm target geometry", "run layout restore --dry-run before retrying")
	}
	if !Close(finalWins[leftID].Frame, leftTarget, Tolerance) || !Close(finalWins[rightID].Frame, rightTarget, Tolerance) {
		for i := range snap.Windows {
			id := snap.Windows[i].ID
			if finalWins[id] != nil {
				snap.Windows[i].Expected = finalWins[id].Frame
			}
		}
		snap.Status = "split_deviation"
		snap.History = appendHistory(snap.History, HistoryEntry{At: m.now(), Action: "split_deviation"})
		_ = m.Store.Save(snap)
		return nil, &protocol.CodedError{Code: "GEOMETRY_DEVIATION", Message: "window manager or minimum/grid constraint kept frames outside 2pt tolerance", Data: map[string]any{
			"snapshotId": snap.ID,
			"left": map[string]any{"target": rectMap(leftTarget), "actual": finalWins[leftID].Frame},
			"right": map[string]any{"target": rectMap(rightTarget), "actual": finalWins[rightID].Frame},
			"recovery": "run layout restore (snapshot Expected updated to measured actual frames)",
		}}
	}
	snap.History = appendHistory(snap.History, HistoryEntry{At: m.now(), Action: "split", Detail: map[string]any{"left": leftID, "right": rightID, "ratio": ratio}})
	if err := m.Store.Save(snap); err != nil {
		return nil, err
	}
	return map[string]any{
		"snapshotId": snap.ID,
		"status":     "split",
		"ratio":      ratio,
		"left":       map[string]any{"id": leftID, "target": rectMap(leftTarget), "actual": finalWins[leftID].Frame},
		"right":      map[string]any{"id": rightID, "target": rectMap(rightTarget), "actual": finalWins[rightID].Frame},
		"focusedId":  focusedID,
	}, nil
}

func rectMap(r Rect) map[string]any {
	return map[string]any{"x": r.X, "y": r.Y, "w": r.W, "h": r.H}
}

func (m *Manager) Restore(ctx context.Context, principal, snapshotID string, dryRun bool) (map[string]any, error) {
	snap, err := m.Store.Load(principal, snapshotID, true)
	if err != nil {
		return nil, err
	}
	ids := make([]int, len(snap.Windows))
	for i, w := range snap.Windows {
		ids[i] = w.ID
	}
	wins, focusedID, err := m.checkCommon(ctx, snap, ids)
	if err != nil {
		return nil, err
	}
	changes := []map[string]any{}
	conflicts := []map[string]any{}
	moves := []map[string]any{}
	restoredIDs := []int{}
	skippedIDs := []int{}
	for _, rec := range snap.Windows {
		w := wins[rec.ID]
		already := Close(w.Frame, rec.Original, Tolerance)
		item := map[string]any{"id": rec.ID, "current": rectMap(w.Frame), "target": rectMap(rec.Original), "alreadyRestored": already}
		changes = append(changes, item)
		if already {
			skippedIDs = append(skippedIDs, rec.ID)
			continue
		}
		if !Close(w.Frame, rec.Expected, Tolerance) {
			conflicts = append(conflicts, item)
			continue
		}
		moves = append(moves, map[string]any{"id": rec.ID, "pid": rec.PID, "target": rectMap(rec.Original), "expected": rectMap(w.Frame), "screenUuid": w.ScreenUUID})
	}
	if dryRun {
		return map[string]any{
			"snapshotId":      snap.ID,
			"dryRun":          true,
			"ready":           len(conflicts) == 0,
			"changes":         changes,
			"conflicts":       conflicts,
			"wouldRestoreFocus": snap.OriginalFocusID,
			"currentFocusedId": focusedID,
		}, nil
	}
	if len(conflicts) > 0 {
		return nil, &protocol.CodedError{Code: "CONFLICT", Message: "windows were moved outside the managed layout; nothing changed", Data: map[string]any{"conflicts": conflicts, "changes": changes}}
	}
	if len(moves) > 0 {
		results, applyErr := m.applyMoves(ctx, moves)
		if applyErr != nil {
			return nil, &protocol.CodedError{Code: "OUTCOME_UNKNOWN", Message: "restore bridge call failed: " + applyErr.Error(), Data: map[string]any{"recovery": "run layout restore --dry-run to read current frames"}}
		}
		for _, r := range results {
			id := numInt(r["id"])
			if r["ok"] == true || r["status"] == "already_at_target" {
				restoredIDs = append(restoredIDs, id)
			}
		}
		time.Sleep(120 * time.Millisecond)
		after, _, _, ierr := m.inspect(ctx, ids)
		for i := range restoredIDs {
			id := restoredIDs[i]
			if ierr != nil || after[id] == nil || !Close(after[id].Frame, recordFor(snap, id).Original, Tolerance) {
				return nil, &protocol.CodedError{Code: "OUTCOME_UNKNOWN", Message: "restore readback differs from target", Data: map[string]any{"windowId": id}}
			}
		}
		for i := range snap.Windows {
			snap.Windows[i].Expected = snap.Windows[i].Original
		}
	}
	focusRestored := true
	if focusedID != snap.OriginalFocusID && snap.OriginalFocusID != 0 {
		if ferr := m.focus(ctx, snap.OriginalFocusID); ferr != nil {
			focusRestored = false
		} else {
			time.Sleep(300 * time.Millisecond)
			fres, ferr := m.Caller.Call(ctx, "window.focused", map[string]any{})
			if ferr == nil {
				fm := asMap(fres)
				wm := asMap(fm["window"])
				if numInt(wm["id"]) != snap.OriginalFocusID {
					focusRestored = false
				}
			} else {
				focusRestored = false
			}
		}
	}
	snap.Status = "restored"
	snap.History = appendHistory(snap.History, HistoryEntry{At: m.now(), Action: "restore", Detail: map[string]any{"restored": restoredIDs, "skipped": skippedIDs}})
	if err := m.Store.Save(snap); err != nil {
		return nil, err
	}
	return map[string]any{
		"snapshotId":      snap.ID,
		"status":          "restored",
		"restored":        restoredIDs,
		"skipped":         skippedIDs,
		"focusRestored":   focusRestored,
		"alreadyRestored": len(moves) == 0,
	}, nil
}
