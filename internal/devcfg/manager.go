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
	"strings"
	"time"

	"hs2-pilot/internal/config"
	"hs2-pilot/internal/protocol"
)

type Caller interface {
	Call(ctx context.Context, op string, args map[string]any) (any, error)
}

type Manager struct {
	Cfg    config.Config
	Caller Caller
}

type statusPayload struct {
	RuntimeID string           `json:"runtimeId"`
	BuildID   *string          `json:"buildId"`
	Ready     bool             `json:"ready"`
	Listeners int              `json:"listeners"`
	Stage     string           `json:"stage"`
	TS        int64            `json:"ts"`
	Events    []map[string]any `json:"events"`
	Message   string           `json:"message"`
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

func (m *Manager) Build(ctx context.Context, entry string) (map[string]any, error) {
	if !m.Cfg.DevEnabled {
		return nil, protocol.E("DEV_DISABLED", "dev build disabled in config", "run hs2-pilot config set --dev-enabled=true and restart the service")
	}
	b := &Builder{Cfg: m.Cfg}
	return b.Build(ctx, entry)
}

func (m *Manager) Status(ctx context.Context) (map[string]any, error) {
	out := map[string]any{
		"enabled": m.Cfg.DevEnabled, "configured": m.Cfg.DevTestConfigDir != "",
		"testConfigDir": m.Cfg.DevTestConfigDir, "candidatePath": m.Cfg.DevCandidatePath,
	}
	st, err := m.fetchStatus(ctx)
	if err != nil {
		out["ipcReachable"] = false
		out["error"] = err.Error()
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
	r := []rune(s)
	if len(r) > 300 {
		s = string(r[:300])
	}
	return s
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
		item := map[string]any{"stage": stage, "message": redact(msg), "ts": e["ts"], "runtimeId": st.RuntimeID}
		out = append(out, item)
	}
	return out
}

func (m *Manager) Diagnostics(ctx context.Context, limit int) (map[string]any, error) {
	st, err := m.fetchStatus(ctx)
	if err != nil {
		return map[string]any{"available": false, "source": "bootstrap and business events only", "error": redact(err.Error()), "items": []any{}}, nil
	}
	return map[string]any{
		"available": st != nil, "source": "bootstrap and business events only (not system console)",
		"items": m.eventSummaries(st, limit), "runtimeId": func() string { if st != nil { return st.RuntimeID }; return "" }(),
	}, nil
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
	if err := config.EnsurePrivateDir(m.Cfg.DevTestConfigDir); err != nil {
		return nil, err
	}
	syntaxErr, err := m.syntaxCheck(ctx, candidate)
	if err != nil {
		return nil, &protocol.CodedError{Code: "SYNTAX_CHECK_FAILED", Message: "candidate JS syntax check failed; running bundle untouched: " + err.Error(), Data: map[string]any{"stage": "syntax", "deployed": false, "detail": syntaxErr}}
	}
	// Candidate can be deployed after syntax validation. Back up the last active bundle first.
	hasPrev := false
	if _, serr := os.Stat(active); serr == nil {
		if err := atomicCopy(active, prev); err != nil {
			return nil, protocol.E("DEPLOY_FAILED", "could not back up current bundle: "+err.Error(), "")
		}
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
	if err := atomicCopy(candidate, active); err != nil {
		return nil, protocol.E("DEPLOY_FAILED", "atomic deployment failed: "+err.Error(), "")
	}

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
						// Verify a real window query through the new runtime.
						_, werr := m.Caller.Call(pollCtx, "window.list", map[string]any{"includeTitle": false})
						if werr == nil {
							return map[string]any{
								"reloaded": true, "buildId": expectedBuildID, "previousBuildId": previousBuildID,
								"runtimeId": st.RuntimeID, "listeners": st.Listeners,
								"verifiedWindowQuery": true, "elapsedMs": int(time.Since(start).Milliseconds()),
							}, nil
						}
					}
				}
			}
		}
		select {
		case <-pollCtx.Done():
			break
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

	// Roll back from process-external files first; never rely on broken code to self-heal.
	rollbackRestored := false
	if hasPrev {
		if rerr := atomicCopy(prev, active); rerr == nil {
			rollbackRestored = true
		}
	}
	rollbackVerified := false
	if rollbackRestored {
		m.reloadTrigger(pollCtx)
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
	msg := fmt.Sprintf("reload failed at stage %s (%s); previous bundle restore attempted", failureStage, failureCode)
	return nil, &protocol.CodedError{
		Code: failureCode, Message: msg,
		Data: map[string]any{
			"stage": failureStage, "expectedBuildId": expectedBuildID, "lastReportedBuildId": buildIDOf(lastStatus),
			"previousBuildId": previousBuildID, "previousRestoredFromDisk": rollbackRestored,
			"rollbackReloadVerified": rollbackVerified,
			"manualRecovery": map[string]any{
				"initJs": filepath.Join(m.Cfg.DevTestConfigDir, "init.js"),
				"steps": []string{"restore " + prev + " to " + active + " if needed", "point configLocation at test init.js and Reload Config from HS2 menu"},
			},
			"events": m.eventSummaries(lastStatus, 10),
		},
	}
}

func buildIDOf(st *statusPayload) any {
	if st != nil && st.BuildID != nil {
		return *st.BuildID
	}
	return nil
}
