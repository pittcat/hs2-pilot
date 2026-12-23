package devcfg

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"hs2-pilot/internal/config"
	"hs2-pilot/internal/protocol"
)

const (
	debugBundleMaxBytes = 1 << 20
	debugKeepMax        = 20
	debugMaxAge         = 7 * 24 * time.Hour
)

var runIDRe = regexp.MustCompile(`^run-[A-Za-z0-9-]{1,60}$`)

type DebugExportOpts struct {
	TraceID string
	RunID   string
}

func inventoryFromStatus(st *statusPayload) map[string]any {
	if st == nil {
		return map[string]any{"available": false, "resources": []any{}, "counts": map[string]int{}, "coverage": "instrumented resources only"}
	}
	res := make([]map[string]any, 0, len(st.Resources))
	counts := map[string]int{}
	for _, r := range st.Resources {
		kind := asString(r["kind"])
		isActive, _ := r["active"].(bool)
		if isActive {
			counts[kind]++
		}
		res = append(res, map[string]any{
			"id": r["id"], "kind": kind, "description": redact(asString(r["description"])),
			"registeredAt": r["registeredAt"], "triggerCount": toInt(r["triggerCount"], 0),
			"lastTriggeredAt": r["lastTriggeredAt"], "active": isActive,
		})
	}
	outCounts := map[string]int{"hotkey": counts["hotkey"], "watcher": counts["watcher"], "timer": counts["timer"]}
	return map[string]any{
		"available": true, "runtimeId": st.RuntimeID, "buildId": buildIDOf(st), "ready": st.Ready,
		"resources": res, "counts": outCounts, "coverage": "instrumented resources only",
	}
}

func (m *Manager) DebugExport(ctx context.Context, opts DebugExportOpts) (map[string]any, error) {
	if opts.TraceID != "" && opts.RunID != "" {
		return nil, protocol.E("INVALID_ARGUMENT", "pass either traceId or runId, not both", "")
	}
	if opts.TraceID != "" && len(opts.TraceID) > 100 {
		return nil, protocol.E("INVALID_ARGUMENT", "traceId too long", "")
	}
	m.evMu.Lock()
	defer m.evMu.Unlock()

	var run map[string]any
	runID := opts.RunID
	traceID := opts.TraceID
	if runID != "" {
		if !runIDRe.MatchString(runID) {
			return nil, protocol.E("INVALID_ARGUMENT", "runId must be a run-* identifier, not a filesystem path", "")
		}
		run = m.getRun(runID)
		if run == nil {
			// Already exported bundle on disk?
			dirPath := filepath.Join(m.stateDir(), "diagnostics", runID)
			if mb, err := os.ReadFile(filepath.Join(dirPath, "manifest.json")); err == nil {
				var manifest map[string]any
				if json.Unmarshal(mb, &manifest) == nil {
					redBytes, _ := json.Marshal(manifest)
					return map[string]any{
						"exported": false, "cached": true, "runId": runID, "traceId": manifest["traceId"],
						"dir": redact(dirPath), "complete": manifest["complete"], "manifest": json.RawMessage(redBytes),
					}, nil
				}
			}
			return nil, protocol.E("RUN_NOT_FOUND", "no test run with runId "+runID+" is recorded in this daemon", "run a test first or omit runId to export current evidence")
		}
		if tid, ok := run["traceId"].(string); ok && traceID == "" {
			traceID = tid
		}
	} else if traceID != "" {
		run = m.findRunByTrace(traceID)
		if run != nil {
			if rid, ok := run["runId"].(string); ok {
				runID = rid
			}
		}
	}
	if runID == "" {
		runID = NewRunID("run")
	}

	st, stErr := m.fetchStatus(ctx)
	mapFn := m.mappedStackFor(filepath.Join(m.Cfg.DevTestConfigDir, "bundle.js"))
	activeBundle := filepath.Join(m.Cfg.DevTestConfigDir, "bundle.js")

	diagItems := []map[string]any{}
	if st != nil {
		for _, e := range st.Events {
			diagItems = append(diagItems, formatDiagnosticItem(e, st.RuntimeID, activeBundle, mapFn))
		}
	}
	bizAll := formatBizEvents(st, 200)
	filterBiz := func(arr []map[string]any) []map[string]any {
		if traceID == "" || run != nil {
			return arr
		}
		out := make([]map[string]any, 0)
		for _, b := range arr {
			if asString(b["traceId"]) == traceID {
				out = append(out, b)
			}
		}
		return out
	}
	filterDiag := func(arr []map[string]any) []map[string]any {
		if traceID == "" || run != nil {
			return arr
		}
		out := make([]map[string]any, 0)
		for _, d := range arr {
			if asString(d["traceId"]) == traceID {
				out = append(out, d)
			}
		}
		return out
	}
	// When a specific traceId is requested and matches items, scope export to it; if nothing carries traceId, export full bounded snapshot and note in missingEvidence.
	missingEvidence := []string{}
	filteredD := filterDiag(diagItems)
	filteredB := filterBiz(bizAll)
	if traceID != "" && run == nil {
		if len(filteredD) > 0 || len(filteredB) > 0 {
			diagItems, bizAll = filteredD, filteredB
		} else {
			missingEvidence = append(missingEvidence, "no diagnostic or business events tagged with traceId "+redact(traceID)+"; bundle contains full recent bounded buffer")
		}
	}

	inv := inventoryFromStatus(st)
	if stErr != nil {
		missingEvidence = append(missingEvidence, "live runtime diagnostics/inventory/events unavailable: "+redact(stErr.Error()))
	}

	// State readback without titles.
	stateRB := map[string]any{}
	healthData, healthErr := m.Caller.Call(ctx, "health", map[string]any{})
	if healthErr == nil {
		hm := asMap(healthData)
		stateRB["health"] = map[string]any{"accessibility": hm["accessibility"], "ipcListening": hm["ipcListening"], "focusedWindowId": hm["focusedWindowId"]}
	} else {
		stateRB["health"] = nil
		missingEvidence = append(missingEvidence, "health state readback failed")
	}
	if wl, err := m.Caller.Call(ctx, "window.list", map[string]any{"includeTitle": false}); err == nil {
		if arr, ok := wl.([]any); ok {
			wins := make([]map[string]any, 0, len(arr))
			for _, w := range arr {
				wm := asMap(w)
				if wm == nil {
					continue
				}
				wins = append(wins, map[string]any{
					"id": wm["id"], "pid": wm["pid"], "app": wm["app"], "bundleId": wm["bundleId"], "frame": wm["frame"],
					"minimized": wm["minimized"], "fullscreen": wm["fullscreen"], "focused": wm["focused"],
				})
			}
			stateRB["windows"] = wins
			stateRB["windowCount"] = len(wins)
		}
	} else {
		missingEvidence = append(missingEvidence, "window.list readback failed")
	}
	if fw, err := m.Caller.Call(ctx, "window.focused", map[string]any{"includeTitle": false}); err == nil {
		fm := asMap(fw)
		if fm != nil {
			stateRB["focusedId"] = fm["id"]
		} else {
			stateRB["focusedId"] = nil
		}
	}
	if sc, err := m.Caller.Call(ctx, "screen.list", map[string]any{}); err == nil {
		if arr, ok := sc.([]any); ok {
			screens := make([]map[string]any, 0, len(arr))
			for _, s := range arr {
				sm := asMap(s)
				screens = append(screens, map[string]any{"id": sm["id"], "uuid": sm["uuid"], "frame": sm["frame"]})
			}
			stateRB["screens"] = screens
		}
	}
	stateRB["config"] = map[string]any{
		"devEnabled": m.Cfg.DevEnabled, "devTestConfigDir": redact(m.Cfg.DevTestConfigDir),
		"buildId": buildIDOf(st), "runtimeId": runtimeIDOf(st), "ready": stReady(st),
	}

	buildID := buildIDOf(st)
	if run != nil {
		if rb, ok := run["buildId"].(string); ok && rb != "" {
			buildID = rb
		}
	}
	scenario := ""
	if run != nil {
		scenario, _ = run["scenario"].(string)
	}
	testResult := any(map[string]any{
		"fromTest": false, "verdict": nil, "scenario": nil, "attempts": 0, "results": []any{},
		"note": "export is not associated with a recorded dev test run",
	})
	if run != nil {
		testResult = run
	}

	reproSteps := []string{}
	if scenario != "" {
		reproSteps = append(reproSteps, "hs2-pilot dev test --suite integration --scenario "+scenario+" --json")
	} else {
		reproSteps = append(reproSteps,
			"hs2-pilot dev status --json",
			"hs2-pilot dev diagnostics --limit 50 --json",
			"hs2-pilot dev build --json (then hs2-pilot dev reload --expected-build-id <buildId> --json to deploy a candidate)",
		)
	}
	repro := map[string]any{
		"traceId": traceID, "runId": runID, "scenario": scenario, "buildId": buildID, "runtimeId": runtimeIDOf(st),
		"steps": reproSteps, "note": "re-run only after inspecting findings; never blind-retry writes with unknown outcomes",
	}

	diagDoc := map[string]any{
		"available": st != nil, "source": "bootstrap and instrumented business events only",
		"runtimeId": runtimeIDOf(st), "buildId": buildID, "dropped": droppedOf(st), "items": diagItems,
	}

	dirPath := filepath.Join(m.stateDir(), "diagnostics", runID)
	if err := config.EnsurePrivateDir(filepath.Dir(dirPath)); err != nil {
		return nil, protocol.E("EVIDENCE_EXPORT_FAILED", err.Error(), "check hs2-pilot state directory permissions")
	}

	redactionCount := 0
	marshalRedacted := func(v any) ([]byte, error) {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(v); err != nil {
			return nil, err
		}
		s := strings.TrimSuffix(buf.String(), "\n")
		redactionCount += strings.Count(s, "<redacted>")
		home, _ := os.UserHomeDir()
		if home != "" {
			redactionCount += strings.Count(s, home)
			s = strings.ReplaceAll(s, home, "~")
		}
		return []byte(s), nil
	}

	missingFiles := []string{}
	rawFiles := map[string][]byte{}
	writeDoc := func(name string, v any) {
		b, err := marshalRedacted(v)
		if err != nil {
			missingFiles = append(missingFiles, name)
			return
		}
		rawFiles[name] = append(b, '\n')
	}

	// Enforce 1 MiB budget by trimming oldest diagnostics/events first if needed.
	trimmed := false
	for {
		// Render line-delimited business events.
		evLines := make([]string, 0, len(bizAll))
		for _, b := range bizAll {
			jb, _ := marshalRedacted(b)
			evLines = append(evLines, string(jb))
		}
		eventsText := ""
		if len(evLines) > 0 {
			eventsText = strings.Join(evLines, "\n") + "\n"
		}
		diagDoc["items"] = diagItems
		writeDoc("diagnostics.json", diagDoc)
		writeDoc("inventory.json", inv)
		writeDoc("test-result.json", testResult)
		writeDoc("state-readback.json", stateRB)
		writeDoc("reproduction.json", repro)
		rawFiles["events.jsonl"] = []byte(eventsText)

		total := 0
		for _, b := range rawFiles {
			total += len(b)
		}
		total += 4096 // conservative manifest.json size allowance
		if total <= debugBundleMaxBytes || (len(diagItems) == 0 && len(bizAll) == 0) {
			break
		}
		trimmed = true
		if len(diagItems) > 20 {
			diagItems = diagItems[len(diagItems)/2:]
		} else if len(bizAll) > 10 {
			bizAll = bizAll[len(bizAll)/2:]
		} else {
			break
		}
	}
	if trimmed {
		missingEvidence = append(missingEvidence, "bundle content trimmed to fit 1 MiB size limit")
	}

	complete := len(missingFiles) == 0 && stErr == nil && !trimmed
	manifest := map[string]any{
		"schemaVersion": 1, "service": "hs2-pilot", "toolVersion": m.Version, "runtimeBundleId": m.BundleID,
		"platform": "darwin", "generatedAt": time.Now().UTC().Format(time.RFC3339),
		"runId": runID, "traceId": traceID, "buildId": buildID, "runtimeId": runtimeIDOf(st),
		"requestId": RequestIDFromContext(ctx),
		"complete":  complete, "truncated": trimmed, "missingFiles": missingFiles, "missingEvidence": missingEvidence,
		"redactionCount": redactionCount,
		"redactionPolicy": []string{
			"window titles excluded (all window queries use includeTitle=false)",
			"bearer tokens and 32+ hex secrets replaced with <redacted>",
			"keys matching token/secret/password/credential replaced with <redacted>",
			"home directory paths replaced with ~",
			"environment variables and source snapshots not collected by default",
		},
		"sizeLimitBytes": debugBundleMaxBytes,
	}

	// Ensure manifest allowance fits; write all files.
	fileMeta := []map[string]any{}
	names := []string{"diagnostics.json", "events.jsonl", "inventory.json", "test-result.json", "state-readback.json", "reproduction.json"}
	sort.Strings(names)
	totalBytes := 0
	for _, name := range names {
		b, ok := rawFiles[name]
		if !ok {
			continue
		}
		if err := config.AtomicWrite(filepath.Join(dirPath, name), b, 0600); err != nil {
			missingFiles = append(missingFiles, name)
			complete = false
			continue
		}
		sum := sha256.Sum256(b)
		fileMeta = append(fileMeta, map[string]any{"name": name, "sha256": hex.EncodeToString(sum[:]), "bytes": len(b)})
		totalBytes += len(b)
	}
	manifest["complete"] = complete
	manifest["missingFiles"] = missingFiles
	manifest["files"] = fileMeta
	mb, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, protocol.E("EVIDENCE_EXPORT_FAILED", err.Error(), "")
	}
	mb = append(mb, '\n')
	if err := config.AtomicWrite(filepath.Join(dirPath, "manifest.json"), mb, 0600); err != nil {
		return nil, protocol.E("EVIDENCE_EXPORT_FAILED", err.Error(), "")
	}
	totalBytes += len(mb)

	m.cleanupDebugBundles(filepath.Dir(dirPath))

	return map[string]any{
		"exported": true, "runId": runID, "traceId": traceID, "dir": redact(dirPath),
		"manifestPath": redact(filepath.Join(dirPath, "manifest.json")),
		"complete":     complete, "truncated": trimmed, "missingFiles": missingFiles, "missingEvidence": missingEvidence,
		"redactionCount": redactionCount, "bytes": totalBytes, "files": fileMeta,
	}, nil
}

func runtimeIDOf(st *statusPayload) string {
	if st == nil {
		return ""
	}
	return st.RuntimeID
}

func stReady(st *statusPayload) bool { return st != nil && st.Ready }

func droppedOf(st *statusPayload) int {
	if st == nil {
		return 0
	}
	return st.Dropped
}

func (m *Manager) cleanupDebugBundles(root string) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	type cand struct {
		name  string
		mtime time.Time
	}
	var dirs []cand
	now := time.Now()
	for _, e := range entries {
		name := e.Name()
		if !runIDRe.MatchString(name) || e.Type()&os.ModeSymlink != 0 {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.IsDir() {
			continue
		}
		if now.Sub(info.ModTime()) > debugMaxAge {
			_ = os.RemoveAll(filepath.Join(root, name))
			continue
		}
		dirs = append(dirs, cand{name: name, mtime: info.ModTime()})
	}
	sort.Slice(dirs, func(i, j int) bool { return dirs[i].mtime.After(dirs[j].mtime) })
	for i := debugKeepMax; i < len(dirs); i++ {
		_ = os.RemoveAll(filepath.Join(root, dirs[i].name))
	}
}
