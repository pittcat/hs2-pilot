package devcfg

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"hs2-pilot/internal/config"
	"hs2-pilot/internal/protocol"
)

type Caller interface {
	Call(ctx context.Context, op string, args map[string]any) (any, error)
}

type Manager struct {
	Cfg      config.Config
	Caller   Caller
	Dir      string // hs2-pilot private state dir (for diagnostics/<runId> bundles)
	BundleID string // embedded runtime pilot.js bundle hash (from bridge manifest)
	Version  string // daemon version string
	evMu     sync.Mutex

	mu          sync.Mutex
	smCache     map[string]*SourceMap
	builds      []map[string]any // recent builds, oldest first (cap 50)
	reloads     []map[string]any // recent reloads, oldest first (cap 50)
	runs        map[string]map[string]any
	runOrder    []string
	obs         map[string]map[string]any
	obsOrder    []string
	lastTraceID string
	lastTest    map[string]any
	Hooks       *TestHooks
}

type statusPayload struct {
	RuntimeID       string           `json:"runtimeId"`
	BuildID         *string          `json:"buildId"`
	Ready           bool             `json:"ready"`
	Listeners       int              `json:"listeners"`
	Stage           string           `json:"stage"`
	TS              int64            `json:"ts"`
	Events          []map[string]any `json:"events"`
	ScenarioCatalog []map[string]any `json:"scenarioCatalog"`
	Dropped         int              `json:"dropped"`
	Traces          []map[string]any `json:"traces"`
	Resources       []map[string]any `json:"resources"`
	BizEvents       []map[string]any `json:"bizEvents"`
	BizDropped      int              `json:"bizDropped"`
	Capabilities    map[string]any   `json:"capabilities"`
}

type DiagnosticsOpts struct {
	After   string
	Limit   int
	Levels  []string
	Stages  []string
	BuildID string
}

func asMap(v any) map[string]any { m, _ := v.(map[string]any); return m }

func (m *Manager) fetchStatus(ctx context.Context) (*statusPayload, error) {
	res, err := m.Caller.Call(ctx, "dev.status", map[string]any{})
	if err != nil {
		return nil, err
	}
	rm := asMap(res)
	st := asMap(rm["status"])
	if st == nil {
		return nil, nil
	}
	raw, _ := json.Marshal(st)
	var sp statusPayload
	if err := json.Unmarshal(raw, &sp); err != nil {
		return nil, err
	}
	return &sp, nil
}

func (m *Manager) stateDir() string {
	if m.Dir != "" {
		return m.Dir
	}
	d, _ := config.DefaultDir()
	return d
}

func (m *Manager) Build(ctx context.Context, entry string) (map[string]any, error) {
	if !m.Cfg.DevEnabled {
		return nil, protocol.E("DEV_DISABLED", "dev build disabled in config", "run hs2-pilot config set --dev-enabled=true and restart the service")
	}
	b := &Builder{Cfg: m.Cfg}
	res, err := b.Build(ctx, entry)
	rec := map[string]any{"ts": time.Now().UTC().Format(time.RFC3339), "entry": entry}
	if err == nil {
		rec["ok"] = true
		rec["buildId"] = res["buildId"]
		rec["stage"] = "done"
		bid := asString(res["buildId"])
		// Persist candidate build metadata next to candidate for restart-safe inspection.
		meta := map[string]any{"buildId": bid, "entry": res["entry"], "candidatePath": res["candidatePath"], "bytes": res["bytes"], "builtAt": rec["ts"]}
		if mb, merr := json.Marshal(meta); merr == nil {
			_ = config.AtomicWrite(asString(res["candidatePath"])+".meta.json", mb, 0600)
		}
	} else {
		rec["ok"] = false
		ce := &protocol.CodedError{}
		if errors.As(err, &ce) {
			rec["code"] = ce.Code
			rec["stage"] = asStringDefault(ce.Data["stage"], "build")
			rec["buildId"] = ce.Data["buildId"]
			rec["diagnostics"] = ce.Data["diagnostics"]
			rec["message"] = ce.Message
		} else {
			rec["code"] = "CONFIG_BUILD_FAILED"
			rec["message"] = redact(err.Error())
		}
	}
	m.recordBuild(rec)
	return res, err
}

func (m *Manager) recordBuild(rec map[string]any) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.builds = append(m.builds, rec)
	if len(m.builds) > 50 {
		m.builds = m.builds[len(m.builds)-50:]
	}
}

func (m *Manager) recordReload(rec map[string]any) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reloads = append(m.reloads, rec)
	if len(m.reloads) > 50 {
		m.reloads = m.reloads[len(m.reloads)-50:]
	}
}

func (m *Manager) recordRun(run map[string]any) {
	runID, _ := run["runId"].(string)
	if runID == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.runs == nil {
		m.runs = map[string]map[string]any{}
	}
	if _, exists := m.runs[runID]; !exists {
		m.runOrder = append(m.runOrder, runID)
	}
	m.runs[runID] = run
	if tid, ok := run["traceId"].(string); ok && tid != "" {
		m.lastTraceID = tid
	}
	if sc, ok := run["scenario"].(string); ok {
		m.lastTest = run
		m.lastTraceID, _ = run["traceId"].(string)
		_ = sc
	}
	for len(m.runOrder) > 50 {
		old := m.runOrder[0]
		m.runOrder = m.runOrder[1:]
		delete(m.runs, old)
	}
}

func (m *Manager) getRun(runID string) map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.runs[runID]
}

func (m *Manager) findRunByTrace(traceID string) map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := len(m.runOrder) - 1; i >= 0; i-- {
		r := m.runs[m.runOrder[i]]
		if r["traceId"] == traceID {
			return r
		}
	}
	return nil
}

func (m *Manager) recordObservation(buildID string, obs map[string]any) {
	if buildID == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.obs == nil {
		m.obs = map[string]map[string]any{}
	}
	if _, ok := m.obs[buildID]; !ok {
		m.obsOrder = append(m.obsOrder, buildID)
	}
	m.obs[buildID] = obs
	for len(m.obsOrder) > 20 {
		old := m.obsOrder[0]
		m.obsOrder = m.obsOrder[1:]
		delete(m.obs, old)
	}
}

func (m *Manager) getObservation(buildID string) map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.obs[buildID]
}

func (m *Manager) Status(ctx context.Context) (map[string]any, error) {
	out := map[string]any{
		"enabled": m.Cfg.DevEnabled, "configured": m.Cfg.DevTestConfigDir != "",
		"testConfigDir": m.Cfg.DevTestConfigDir, "candidatePath": m.Cfg.DevCandidatePath,
	}
	st, err := m.fetchStatus(ctx)
	if err != nil {
		out["ipcReachable"] = false
		out["error"] = redact(err.Error())
		return out, nil
	}
	out["ipcReachable"] = true
	if st == nil {
		out["bootstrapLoaded"] = false
		return out, nil
	}
	out["bootstrapLoaded"] = true
	out["runtime"] = st
	return out, nil
}

var hexTokenRe = regexp.MustCompile(`\b[0-9a-fA-F]{32,}\b`)

func redact(s string) string {
	home, _ := os.UserHomeDir()
	if home != "" {
		s = strings.ReplaceAll(s, home, "~")
	}
	s = hexTokenRe.ReplaceAllString(s, "<redacted>")
	s = redactBearerRe.ReplaceAllString(s, "Bearer <redacted>")
	r := []rune(s)
	if len(r) > 300 {
		s = string(r[:300])
	}
	return s
}

var redactBearerRe = regexp.MustCompile(`(?i)Bearer\s+[A-Za-z0-9._~+/=-]{8,}`)

func redactData(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, val := range x {
			if isSecretKey(k) {
				out[k] = "<redacted>"
				continue
			}
			out[k] = redactData(val)
		}
		return out
	case []any:
		out := make([]any, 0, len(x))
		for _, val := range x {
			out = append(out, redactData(val))
		}
		return out
	case string:
		return redact(x)
	default:
		return v
	}
}

func isSecretKey(k string) bool {
	lk := strings.ToLower(k)
	return strings.Contains(lk, "token") || strings.Contains(lk, "secret") || strings.Contains(lk, "password") || strings.Contains(lk, "credential")
}

func (m *Manager) mappedStackFor(activeBundle string) func(stack []string) ([]string, []string, bool) {
	mapPath := activeBundle + ".map"
	fi, err := os.Stat(mapPath)
	if err != nil {
		return nil
	}
	// Invalidate cache when map file changes (mtime/size key).
	key := mapPath + fmt.Sprintf(":%d:%d", fi.ModTime().UnixNano(), fi.Size())
	m.mu.Lock()
	if m.smCache != nil {
		if sm, ok := m.smCache[key]; ok {
			m.mu.Unlock()
			return func(stack []string) ([]string, []string, bool) {
				return MapStack(sm, stack, activeBundle)
			}
		}
	}
	m.mu.Unlock()
	sm, err := readSourceMap(mapPath)
	if err != nil {
		return nil
	}
	m.mu.Lock()
	if m.smCache == nil {
		m.smCache = map[string]*SourceMap{}
	}
	for k := range m.smCache {
		if strings.HasPrefix(k, mapPath+":") {
			delete(m.smCache, k)
		}
	}
	m.smCache[key] = sm
	m.mu.Unlock()
	return func(stack []string) ([]string, []string, bool) {
		return MapStack(sm, stack, activeBundle)
	}
}

func stageMatches(eventStage string, filter []string) bool {
	if len(filter) == 0 {
		return true
	}
	want := map[string]bool{}
	for _, s := range filter {
		want[strings.ToLower(s)] = true
	}
	es := strings.ToLower(eventStage)
	if want[es] {
		return true
	}
	if es == "runtime_error" && want["runtime_init"] {
		return true
	}
	if es == "runtime_init" && want["runtime_error"] {
		return true
	}
	return false
}

var diagCursorRe = regexp.MustCompile(`^(rt-[A-Za-z0-9-]+):(\d+)$`)

// Diagnostics returns incremental filtered diagnostic events with opaque cursors.
func (m *Manager) Diagnostics(ctx context.Context, opts DiagnosticsOpts) (map[string]any, error) {
	if opts.Limit == 0 {
		opts.Limit = 20
	}
	if opts.Limit < 1 || opts.Limit > 100 {
		return nil, protocol.E("INVALID_ARGUMENT", "limit must be in [1,100]", "")
	}
	for _, l := range opts.Levels {
		switch strings.ToLower(l) {
		case "debug", "info", "warn", "error":
		default:
			return nil, protocol.E("INVALID_ARGUMENT", "levels entries must be one of debug, info, warn, error", "")
		}
	}
	if len(opts.Stages) > 20 || len(opts.Levels) > 4 || len(opts.BuildID) > 100 {
		return nil, protocol.E("INVALID_ARGUMENT", "diagnostic filter lists too large", "")
	}
	var afterRT string
	var afterSeq int
	if opts.After != "" {
		if len(opts.After) > 120 {
			return nil, protocol.E("INVALID_ARGUMENT", "after cursor too long", "")
		}
		mt := diagCursorRe.FindStringSubmatch(opts.After)
		if mt == nil {
			return nil, protocol.E("INVALID_ARGUMENT", "after cursor is not a valid opaque cursor", "")
		}
		afterRT = mt[1]
		afterSeq, _ = strconv.Atoi(mt[2])
	}
	st, err := m.fetchStatus(ctx)
	activeBundle := filepath.Join(m.Cfg.DevTestConfigDir, "bundle.js")
	mapFn := m.mappedStackFor(activeBundle)
	if err != nil {
		out := map[string]any{
			"available": false, "source": "bootstrap and instrumented business events only", "error": redact(err.Error()),
			"items": []any{}, "nextCursor": opts.After, "dropped": 0, "reset": false,
		}
		return out, nil
	}
	return buildDiagnosticsPage(st, activeBundle, opts, afterRT, afterSeq, mapFn), nil
}

func buildDiagnosticsPage(st *statusPayload, activeBundle string, opts DiagnosticsOpts, afterRT string, afterSeq int, mapFn func([]string) ([]string, []string, bool)) map[string]any {
	if st == nil {
		return map[string]any{
			"available": false, "source": "bootstrap and instrumented business events only",
			"runtimeId": "", "items": []any{}, "nextCursor": opts.After, "dropped": 0, "reset": false,
		}
	}
	allowedLevels := map[string]bool{}
	for _, l := range opts.Levels {
		allowedLevels[strings.ToLower(l)] = true
	}
	allEvents := st.Events
	latestSeq := 0
	oldestSeq := 0
	if len(allEvents) > 0 {
		latestSeq = toInt(allEvents[len(allEvents)-1]["seq"], 0)
		oldestSeq = toInt(allEvents[0]["seq"], 0)
	}
	var filtered []map[string]any
	examinedMax := afterSeq
	for _, e := range allEvents {
		seq := toInt(e["seq"], 0)
		stage := asString(e["stage"])
		lvl := strings.ToLower(asStringDefault(e["level"], levelForStageGo(stage)))
		if opts.After != "" && afterRT == st.RuntimeID {
			if seq <= afterSeq {
				continue
			}
		}
		if len(allowedLevels) > 0 && !allowedLevels[lvl] {
			continue
		}
		if !stageMatches(stage, opts.Stages) {
			continue
		}
		if opts.BuildID != "" {
			bid, _ := e["buildId"].(string)
			if bid != opts.BuildID {
				continue
			}
		}
		filtered = append(filtered, e)
	}
	// Compute examinedMax over ALL events > afterSeq (including filtered-out ones) when reaching buffer end.
	if opts.After != "" && afterRT == st.RuntimeID {
		for _, e := range allEvents {
			seq := toInt(e["seq"], 0)
			if seq > afterSeq && seq > examinedMax {
				examinedMax = seq
			}
		}
	}

	reset := false
	var selected []map[string]any
	if opts.After == "" || afterRT != st.RuntimeID {
		if opts.After != "" && afterRT != st.RuntimeID {
			reset = true
		}
		if len(filtered) > opts.Limit {
			selected = filtered[len(filtered)-opts.Limit:]
		} else {
			selected = filtered
		}
	} else {
		if len(filtered) > opts.Limit {
			selected = filtered[:opts.Limit]
			examinedMax = toInt(selected[len(selected)-1]["seq"], afterSeq)
		} else {
			selected = filtered
			if examinedMax < afterSeq {
				examinedMax = afterSeq
			}
		}
	}

	items := make([]map[string]any, 0, len(selected))
	for _, e := range selected {
		items = append(items, formatDiagnosticItem(e, st.RuntimeID, activeBundle, mapFn))
	}
	nextCursor := ""
	if len(items) > 0 {
		nextCursor = asString(items[len(items)-1]["cursor"])
	} else if opts.After != "" && !reset && afterRT == st.RuntimeID {
		nextCursor = st.RuntimeID + ":" + strconv.Itoa(examinedMax)
	} else {
		nextCursor = st.RuntimeID + ":" + strconv.Itoa(latestSeq)
	}
	out := map[string]any{
		"available": true, "source": "bootstrap and instrumented business events only",
		"runtimeId": st.RuntimeID, "reset": reset, "items": items, "nextCursor": nextCursor, "dropped": st.Dropped,
		"droppedSinceAfter": 0,
	}
	if opts.After != "" && !reset && oldestSeq > 0 && afterSeq < oldestSeq-1 {
		out["droppedSinceAfter"] = oldestSeq - 1 - afterSeq
	}
	return out
}

func levelForStageGo(stage string) string {
	switch stage {
	case "runtime_error", "runtime_init", "error", "callback_error":
		return "error"
	case "warn", "warning":
		return "warn"
	default:
		return "info"
	}
}

func formatDiagnosticItem(e map[string]any, rt, activeBundle string, mapFn func([]string) ([]string, []string, bool)) map[string]any {
	stage := asString(e["stage"])
	seq := toInt(e["seq"], 0)
	var stack []string
	if raw, ok := e["stack"].([]any); ok {
		for _, s := range raw {
			if str, ok := s.(string); ok {
				stack = append(stack, redact(str))
			}
		}
	} else if ss, ok := e["stack"].([]string); ok {
		for _, str := range ss {
			stack = append(stack, redact(str))
		}
	}
	if stack == nil {
		stack = []string{}
	}
	cursor := asString(e["cursor"])
	if cursor == "" && rt != "" {
		cursor = rt + ":" + strconv.Itoa(seq)
	}
	var bid any = nil
	switch b := e["buildId"].(type) {
	case string:
		bid = b
	case *string:
		if b != nil {
			bid = *b
		}
	}
	item := map[string]any{
		"cursor": cursor, "seq": seq, "ts": e["ts"], "runtimeId": asStringDefault(e["runtimeId"], rt),
		"buildId": bid, "level": strings.ToLower(asStringDefault(e["level"], levelForStageGo(stage))),
		"stage": stage, "message": redact(asString(e["message"])), "data": redactData(e["data"]),
		"stack": stack, "sourceMapped": false,
	}
	if mapFn != nil && len(stack) > 0 {
		mapped, rawS, ok := mapFn(stack)
		if ok {
			item["stack"] = mapped
			item["rawStack"] = rawS
			item["sourceMapped"] = true
		}
	}
	if tid := asString(e["traceId"]); tid != "" {
		item["traceId"] = redact(tid)
	}
	if rid := asString(e["resourceId"]); rid != "" {
		item["resourceId"] = redact(rid)
	}
	return item
}

func (m *Manager) eventSummaries(st *statusPayload, limit int) []map[string]any {
	if st == nil || len(st.Events) == 0 {
		return []map[string]any{}
	}
	start := 0
	if len(st.Events) > limit {
		start = len(st.Events) - limit
	}
	out := make([]map[string]any, 0, len(st.Events)-start)
	for _, e := range st.Events[start:] {
		stage, _ := e["stage"].(string)
		msg, _ := e["message"].(string)
		item := map[string]any{"stage": stage, "level": asStringDefault(e["level"], levelForStageGo(stage)), "message": redact(msg), "ts": e["ts"], "runtimeId": st.RuntimeID, "cursor": e["cursor"]}
		out = append(out, item)
	}
	return out
}

func checkNoSymlink(p string) (string, error) {
	fi, err := os.Lstat(p)
	if err != nil {
		return "", err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("symlink not allowed: %s", p)
	}
	if !fi.Mode().IsRegular() {
		return "", fmt.Errorf("not a regular file: %s", p)
	}
	return filepath.EvalSymlinks(p)
}

func (m *Manager) validatePaths() (candidate, active, prev string, err error) {
	td := m.Cfg.DevTestConfigDir
	if td == "" || !filepath.IsAbs(td) || filepath.Clean(td) == "/" {
		return "", "", "", errors.New("devTestConfigDir must be an explicit absolute non-root directory")
	}
	home, _ := os.UserHomeDir()
	dailyDirs := []string{filepath.Join(home, ".config", "Hammerspoon2"), filepath.Join(home, ".hammerspoon")}
	for _, dd := range dailyDirs {
		if filepath.Clean(td) == dd {
			return "", "", "", fmt.Errorf("refusing daily config directory %s; use an isolated test config directory", td)
		}
	}
	candidate = m.Cfg.DevCandidatePath
	if candidate == "" {
		candidate = filepath.Join(m.Cfg.DevProjectDir, "dist", "bundle.js")
	}
	active = filepath.Join(td, "bundle.js")
	prev = filepath.Join(td, "bundle.prev.js")
	if filepath.Clean(candidate) == filepath.Clean(active) {
		return "", "", "", errors.New("candidate path must differ from active bundle.js")
	}
	candResolved, err := checkNoSymlink(candidate)
	if err != nil {
		return "", "", "", err
	}
	if m.Cfg.DevProjectDir != "" {
		projResolved, perr := filepath.EvalSymlinks(m.Cfg.DevProjectDir)
		if perr != nil || !(candResolved == projResolved || strings.HasPrefix(candResolved, projResolved+string(filepath.Separator))) {
			return "", "", "", errors.New("candidate path must resolve inside devProjectDir")
		}
	}
	return candidate, active, prev, nil
}

func (m *Manager) syntaxCheck(ctx context.Context, path string) (string, error) {
	node := m.Cfg.DevNodePath
	if node == "" {
		node, _ = exec.LookPath("node")
	}
	if node == "" {
		return "", errors.New("node is required only for local P4 syntax checks and was not found")
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, node, "--check", path)
	cmd.WaitDelay = 2 * time.Second
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=en_US.UTF-8"}
	err := cmd.Run()
	if err != nil {
		return redact(buf.String()), err
	}
	return "", nil
}

func atomicCopy(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return config.AtomicWrite(dst, data, 0600)
}

// syncMapPair copies src+".map" to dst+".map" or removes stale dst map if source map is absent.
func syncMapPair(src, dst string) {
	if data, err := os.ReadFile(src + ".map"); err == nil {
		_ = config.AtomicWrite(dst+".map", data, 0600)
	} else if os.IsNotExist(err) {
		_ = os.Remove(dst + ".map")
	}
}

func (m *Manager) reloadTrigger(ctx context.Context) {
	_, _ = m.Caller.Call(ctx, "config.reload", map[string]any{})
}

func (m *Manager) Reload(ctx context.Context, expectedBuildID string) (map[string]any, error) {
	if !m.Cfg.DevEnabled {
		return nil, protocol.E("DEV_DISABLED", "dev reload disabled in config", "")
	}
	candidate, active, prev, err := m.validatePaths()
	if err != nil {
		return nil, protocol.E("INVALID_CONFIG", err.Error(), "check devTestConfigDir and devCandidatePath and ensure no symlinks")
	}
	return m.deployAndVerify(ctx, candidate, active, prev, expectedBuildID, false)
}

// deployAndVerify deploys srcCandidate to active with prev backup, verifies buildId/runtimeId/ready/window query,
// and rolls back from prev on failure. It commits verified version metadata on normal reloads.
func (m *Manager) deployAndVerify(ctx context.Context, srcCandidate, active, prev, expectedBuildID string, isRollback bool) (map[string]any, error) {
	if err := config.EnsurePrivateDir(m.Cfg.DevTestConfigDir); err != nil {
		return nil, err
	}
	syntaxErr, err := m.syntaxCheck(ctx, srcCandidate)
	if err != nil {
		m.recordReload(map[string]any{"ts": time.Now().UTC().Format(time.RFC3339), "ok": false, "code": "SYNTAX_CHECK_FAILED", "stage": "syntax", "expectedBuildId": expectedBuildID, "deployed": false})
		return nil, &protocol.CodedError{Code: "SYNTAX_CHECK_FAILED", Message: "candidate JS syntax check failed; running bundle untouched: " + err.Error(), Data: map[string]any{"stage": "syntax", "deployed": false, "detail": syntaxErr, "candidateUnchanged": true, "runningUnchanged": true}}
	}
	hasPrev := false
	if _, serr := os.Stat(active); serr == nil {
		if err := atomicCopy(active, prev); err != nil {
			return nil, protocol.E("DEPLOY_FAILED", "could not back up current bundle: "+err.Error(), "")
		}
		syncMapPair(active, prev)
		hasPrev = true
	}
	beforeStatus, _ := m.fetchStatus(ctx)
	baselineRuntime := ""
	previousBuildID := ""
	if beforeStatus != nil {
		baselineRuntime = beforeStatus.RuntimeID
		if beforeStatus.BuildID != nil {
			previousBuildID = *beforeStatus.BuildID
		}
	}
	if err := atomicCopy(srcCandidate, active); err != nil {
		return nil, protocol.E("DEPLOY_FAILED", "atomic deployment failed: "+err.Error(), "")
	}
	syncMapPair(srcCandidate, active)

	start := time.Now()
	m.reloadTrigger(ctx)
	newRuntime := ""
	failureCode := ""
	failureStage := ""
	var lastStatus *statusPayload
	seenWrongBuild := false
	lastFetchFailed := false

	pollCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	for {
		st, ferr := m.fetchStatus(pollCtx)
		lastFetchFailed = ferr != nil
		if ferr == nil {
			lastStatus = st
			if st != nil {
				if st.RuntimeID != baselineRuntime && st.RuntimeID != "" {
					newRuntime = st.RuntimeID
				}
				if st.Stage == "runtime_error" {
					failureCode = "RUNTIME_INIT_FAILED"
					failureStage = "runtime_init"
					break
				}
				if newRuntime != "" {
					if st.BuildID != nil && *st.BuildID != expectedBuildID {
						seenWrongBuild = true
						failureCode, failureStage = "BUILD_ID_MISMATCH", "version_verify"
						break
					}
					if st.Ready && st.BuildID != nil && *st.BuildID == expectedBuildID {
						_, werr := m.Caller.Call(pollCtx, "window.list", map[string]any{"includeTitle": false})
						if werr == nil {
							res := map[string]any{
								"reloaded": true, "buildId": expectedBuildID, "previousBuildId": previousBuildID,
								"runtimeId": st.RuntimeID, "listeners": st.Listeners,
								"verifiedWindowQuery": true, "elapsedMs": int(time.Since(start).Milliseconds()),
							}
							m.recordReload(map[string]any{
								"ts": time.Now().UTC().Format(time.RFC3339), "ok": true, "buildId": expectedBuildID,
								"previousBuildId": previousBuildID, "runtimeId": st.RuntimeID, "stage": "ready",
							})
							m.recordObservation(expectedBuildID, observationFromStatus(st))
							if err := m.commitVerifiedVersion(expectedBuildID, srcCandidate, previousBuildID, isRollback); err != nil {
								ce := &protocol.CodedError{}
								if errors.As(err, &ce) {
									ce.Data = map[string]any{"reloaded": true, "buildId": expectedBuildID, "runtimeId": st.RuntimeID, "versionStored": false}
									return nil, ce
								}
								return nil, &protocol.CodedError{
									Code:    "VERSION_STORE_WRITE_FAILED",
									Message: "bundle is verified running, but version metadata commit failed: " + err.Error(),
									Data:    map[string]any{"reloaded": true, "buildId": expectedBuildID, "runtimeId": st.RuntimeID, "versionStored": false},
								}
							}
							res["versionStored"] = true
							return res, nil
						}
					}
				}
			}
		}
		select {
		case <-pollCtx.Done():
		default:
		}
		if pollCtx.Err() != nil {
			if lastFetchFailed {
				failureCode, failureStage = "IPC_UNREACHABLE", "reload_ipc"
			} else if seenWrongBuild {
				failureCode, failureStage = "BUILD_ID_MISMATCH", "version_verify"
			} else {
				failureCode, failureStage = "RELOAD_TIMEOUT", "ready_wait"
			}
			break
		}
		time.Sleep(200 * time.Millisecond)
	}

	rollbackRestored := false
	if hasPrev {
		if rerr := atomicCopy(prev, active); rerr == nil {
			syncMapPair(prev, active)
			rollbackRestored = true
		}
	}
	rollbackVerified := false
	if rollbackRestored {
		m.reloadTrigger(context.Background())
		rbCtx, rbCancel := context.WithTimeout(context.Background(), 15*time.Second)
		for rbCtx.Err() == nil {
			st, rerr := m.fetchStatus(rbCtx)
			if rerr == nil && st != nil && st.RuntimeID != "" && st.RuntimeID != newRuntime && st.Ready && st.Stage != "runtime_error" && (previousBuildID == "" || (st.BuildID != nil && *st.BuildID == previousBuildID)) {
				rollbackVerified = true
				break
			}
			time.Sleep(200 * time.Millisecond)
		}
		rbCancel()
	}
	m.recordReload(map[string]any{
		"ts": time.Now().UTC().Format(time.RFC3339), "ok": false, "code": failureCode, "stage": failureStage,
		"expectedBuildId": expectedBuildID, "previousBuildId": previousBuildID, "lastReportedBuildId": buildIDOf(lastStatus),
		"previousRestoredFromDisk": rollbackRestored, "rollbackReloadVerified": rollbackVerified,
	})
	msg := fmt.Sprintf("reload failed at stage %s (%s); previous bundle restore attempted", failureStage, failureCode)
	return nil, &protocol.CodedError{
		Code: failureCode, Message: msg,
		Data: map[string]any{
			"stage": failureStage, "expectedBuildId": expectedBuildID, "lastReportedBuildId": buildIDOf(lastStatus),
			"previousBuildId": previousBuildID, "previousRestoredFromDisk": rollbackRestored,
			"rollbackReloadVerified": rollbackVerified,
			"manualRecovery": map[string]any{
				"initJs": filepath.Join(m.Cfg.DevTestConfigDir, "init.js"),
				"steps":  []string{"restore " + prev + " to " + active + " if needed", "point configLocation at test init.js and Reload Config from HS2 menu"},
			},
			"events": m.eventSummaries(lastStatus, 10),
		},
	}
}

func observationFromStatus(st *statusPayload) map[string]any {
	typeSig := ""
	typeSeen := map[string]int{}
	for _, b := range st.BizEvents {
		t := asString(b["type"])
		typeSeen[t]++
		typeSig += t + ","
	}
	counts := map[string]int{}
	for _, r := range st.Resources {
		k := asString(r["kind"])
		counts[k]++
	}
	return map[string]any{
		"ts": time.Now().UTC().Format(time.RFC3339), "runtimeId": st.RuntimeID, "buildId": buildIDOf(st),
		"counts": counts, "resourceTotal": len(st.Resources), "eventTypeCounts": typeSeen, "eventSignature": typeSig,
		"bizEventCount": len(st.BizEvents),
	}
}

func buildIDOf(st *statusPayload) any {
	if st != nil && st.BuildID != nil {
		return *st.BuildID
	}
	return nil
}
