package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"hs2-pilot/internal/bridge"
	"hs2-pilot/internal/config"
	"hs2-pilot/internal/devcfg"
	"hs2-pilot/internal/layout"
	"hs2-pilot/internal/policy"
	"hs2-pilot/internal/protocol"
	"hs2-pilot/internal/queue"
)

const AppVersion = "0.3.0-dev"

var previewPTYRe = regexp.MustCompile(`^/dev/(ttys[0-9]{3,4}|pts/[0-9]{1,6})$`)

type APIReader interface {
	Search(query string, limit int) (map[string]any, error)
	Inspect(symbol string) (map[string]any, error)
}

type DevController interface {
	Status(ctx context.Context) (map[string]any, error)
	Reload(ctx context.Context, expectedBuildID string) (map[string]any, error)
	Build(ctx context.Context, entry string) (map[string]any, error)
	Diagnostics(ctx context.Context, opts devcfg.DiagnosticsOpts) (map[string]any, error)
	Diagnose(ctx context.Context, opts devcfg.DiagnoseOpts) (map[string]any, error)
	DebugExport(ctx context.Context, opts devcfg.DebugExportOpts) (map[string]any, error)
	Inventory(ctx context.Context) (map[string]any, error)
	Events(ctx context.Context, opts devcfg.EventOpts) (map[string]any, error)
	Versions(ctx context.Context) (map[string]any, error)
	Rollback(ctx context.Context, buildID string) (map[string]any, error)
	Test(ctx context.Context, opts devcfg.TestOpts) (map[string]any, error)
}

type App struct {
	Dir     string
	Config  config.Config
	Bridge  *bridge.Bridge
	Layout  *layout.Manager
	Queue   *queue.Scheduler
	API     APIReader
	Dev     DevController
	Notify  NotifyService
	started time.Time

	serversMu    sync.Mutex
	servers      map[string]*mcp.Server
	EventHandler http.Handler
	ClickHandler http.Handler
}

type NotifyService interface {
	History(limit int) (map[string]any, error)
	TestNotify(ctx context.Context, title, body, eventID string) (map[string]any, error)
}

func NewApp(dir string, cfg config.Config, b *bridge.Bridge) *App {
	lm := &layout.Manager{Store: layout.Store{Dir: dir}, Caller: b, BrowserBundleIDs: cfg.BrowserBundleIDs}
	return &App{
		Dir: dir, Config: cfg, Bridge: b, Layout: lm,
		Queue: queue.NewScheduler(16), started: time.Now(),
		servers: map[string]*mcp.Server{},
	}
}

func (a *App) Close() { a.Queue.Close() }

func decodeArgs(raw json.RawMessage, dst any) error {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		trimmed = "{}"
	}
	if len(trimmed) > 32*1024 {
		return protocol.E("INVALID_ARGUMENT", "tool arguments too large", "")
	}
	if err := protocol.DecodeStrict([]byte(trimmed), dst); err != nil {
		return protocol.E("INVALID_ARGUMENT", "invalid arguments: "+err.Error(), "")
	}
	return nil
}

func (a *App) RunTool(ctx context.Context, p policy.Principal, name string, raw json.RawMessage) (map[string]any, error) {
	if !policy.CanCall(p, name) {
		return nil, protocol.E("FORBIDDEN", "credential does not grant scope for "+name, "use a credential with the required scope; CLI flags cannot elevate permissions")
	}
	res, err := a.Queue.Submit(ctx, func(jctx context.Context) (any, error) {
		return a.runToolInner(jctx, p, name, raw)
	})
	if err != nil {
		return nil, err
	}
	if res == nil {
		return map[string]any{}, nil
	}
	return res.(map[string]any), nil
}

func (a *App) runToolInner(ctx context.Context, p policy.Principal, name string, raw json.RawMessage) (map[string]any, error) {
	switch name {
	case "hs2_health":
		return a.health(ctx), nil
	case "hs2_window_list":
		var in struct {
			PID          *int  `json:"pid"`
			IncludeTitle *bool `json:"includeTitle"`
		}
		if err := decodeArgs(raw, &in); err != nil {
			return nil, err
		}
		includeTitle := in.IncludeTitle != nil && *in.IncludeTitle
		if includeTitle && !p.Has(policy.ScopeTitles) {
			return nil, protocol.E("FORBIDDEN", "window titles require the titles scope", "request a credential with titles scope")
		}
		args := map[string]any{"includeTitle": includeTitle}
		if in.PID != nil {
			if *in.PID <= 0 {
				return nil, protocol.E("INVALID_ARGUMENT", "pid must be positive", "")
			}
			args["pid"] = *in.PID
		}
		data, err := a.Bridge.Call(ctx, "window.list", args)
		if err != nil {
			return nil, err
		}
		wins, _ := data.([]any)
		return map[string]any{"windows": wins, "count": len(wins), "titlesIncluded": includeTitle}, nil
	case "hs2_window_focused":
		var in struct {
			IncludeTitle *bool `json:"includeTitle"`
		}
		if err := decodeArgs(raw, &in); err != nil {
			return nil, err
		}
		includeTitle := in.IncludeTitle != nil && *in.IncludeTitle
		if includeTitle && !p.Has(policy.ScopeTitles) {
			return nil, protocol.E("FORBIDDEN", "window titles require the titles scope", "request a credential with titles scope")
		}
		data, err := a.Bridge.Call(ctx, "window.focused", map[string]any{"includeTitle": includeTitle})
		if err != nil {
			return nil, err
		}
		m, _ := data.(map[string]any)
		return m, nil
	case "hs2_screen_list":
		var in struct{}
		if err := decodeArgs(raw, &in); err != nil {
			return nil, err
		}
		data, err := a.Bridge.Call(ctx, "screen.list", map[string]any{})
		if err != nil {
			return nil, err
		}
		screens, _ := data.([]any)
		return map[string]any{"screens": screens, "count": len(screens), "coordinateUnit": "pt"}, nil
	case "hs2_layout_save":
		if !a.Config.LayoutEnabled {
			return nil, protocol.E("LAYOUT_DISABLED", "layout feature is disabled in config", "run hs2-pilot config set --layout-enabled=true and restart the service")
		}
		var in struct {
			WindowIDs  []int  `json:"windowIds"`
			SnapshotID string `json:"snapshotId"`
		}
		if err := decodeArgs(raw, &in); err != nil {
			return nil, err
		}
		snap, err := a.Layout.Save(ctx, p.Name, in.WindowIDs, in.SnapshotID)
		if err != nil {
			return nil, err
		}
		return snapshotSummary(snap), nil
	case "hs2_layout_split":
		if !a.Config.LayoutEnabled {
			return nil, protocol.E("LAYOUT_DISABLED", "layout feature is disabled in config", "enable layout in config and restart service")
		}
		var in struct {
			LeftID     int     `json:"leftId"`
			RightID    int     `json:"rightId"`
			Ratio      float64 `json:"ratio"`
			SnapshotID string  `json:"snapshotId"`
		}
		if err := decodeArgs(raw, &in); err != nil {
			return nil, err
		}
		if in.SnapshotID == "" {
			return nil, protocol.E("INVALID_ARGUMENT", "snapshotId is required", "")
		}
		return a.Layout.Split(ctx, p.Name, in.LeftID, in.RightID, in.Ratio, in.SnapshotID)
	case "hs2_layout_restore":
		if !a.Config.LayoutEnabled {
			return nil, protocol.E("LAYOUT_DISABLED", "layout feature is disabled in config", "enable layout in config and restart service")
		}
		var in struct {
			SnapshotID string `json:"snapshotId"`
			DryRun     bool   `json:"dryRun"`
		}
		if err := decodeArgs(raw, &in); err != nil {
			return nil, err
		}
		if in.SnapshotID == "" {
			return nil, protocol.E("INVALID_ARGUMENT", "snapshotId is required", "")
		}
		return a.Layout.Restore(ctx, p.Name, in.SnapshotID, in.DryRun)
	case "hs2_layout_preview":
		if !a.Config.LayoutEnabled {
			return nil, protocol.E("LAYOUT_DISABLED", "layout feature is disabled in config", "")
		}
		if !a.Config.PreviewEnabled {
			return nil, protocol.E("PREVIEW_DISABLED", "preview bridge calls are disabled in config (set previewEnabled=true)", "")
		}
		var in struct {
			Action    string `json:"action"`
			URI       string `json:"uri"`
			SourceTty string `json:"sourceTty"`
		}
		if err := decodeArgs(raw, &in); err != nil {
			return nil, err
		}
		args := map[string]any{"action": in.Action}
		if in.Action == "open" {
			if in.URI == "" {
				return nil, protocol.E("INVALID_ARGUMENT", "uri is required for preview open", "")
			}
			if in.SourceTty == "" {
				return nil, protocol.E("INVALID_ARGUMENT", "sourceTty is required for preview open", "pass the local PTY device (for example /dev/ttys003) of the terminal that initiated the preview")
			}
			if !previewPTYRe.MatchString(in.SourceTty) {
				return nil, protocol.E("INVALID_ARGUMENT", "sourceTty must be a local PTY device name", "")
			}
			args["uri"] = in.URI
			args["source"] = map[string]any{"tty": in.SourceTty}
		} else {
			if in.URI != "" || in.SourceTty != "" {
				return nil, protocol.E("INVALID_ARGUMENT", "uri and sourceTty are only allowed with action=open", "")
			}
		}
		data, err := a.Bridge.Call(ctx, "preview.bridge", args)
		if err != nil {
			return nil, err
		}
		m, _ := data.(map[string]any)
		if m == nil {
			m = map[string]any{"result": data}
		}
		return m, nil
	case "hs2_api_search":
		if a.API == nil {
			return nil, protocol.E("API_INDEX_MISSING", "API index is not available; run hs2-pilot api index first", "hs2-pilot api index")
		}
		var in struct {
			Query string `json:"query"`
			Limit int    `json:"limit"`
		}
		if err := decodeArgs(raw, &in); err != nil {
			return nil, err
		}
		if strings.TrimSpace(in.Query) == "" || len(in.Query) > 200 {
			return nil, protocol.E("INVALID_ARGUMENT", "query must be 1..200 characters", "")
		}
		if in.Limit < 0 || in.Limit > 100 {
			return nil, protocol.E("INVALID_ARGUMENT", "limit must be in [1,100]", "")
		}
		return a.API.Search(in.Query, in.Limit)
	case "hs2_api_inspect":
		if a.API == nil {
			return nil, protocol.E("API_INDEX_MISSING", "API index is not available; run hs2-pilot api index first", "hs2-pilot api index")
		}
		var in struct {
			Symbol string `json:"symbol"`
		}
		if err := decodeArgs(raw, &in); err != nil {
			return nil, err
		}
		if strings.TrimSpace(in.Symbol) == "" || len(in.Symbol) > 200 {
			return nil, protocol.E("INVALID_ARGUMENT", "symbol must be 1..200 characters", "")
		}
		return a.API.Inspect(in.Symbol)
	case "hs2_config_status":
		if a.Dev == nil {
			return map[string]any{"enabled": false, "configured": false}, nil
		}
		return a.Dev.Status(ctx)
	case "hs2_config_reload":
		if !a.Config.DevEnabled || a.Dev == nil {
			return nil, protocol.E("DEV_DISABLED", "config reload requires devEnabled=true and a configured dev test directory", "configure dev paths and restart service")
		}
		var in struct {
			ExpectedBuildID string `json:"expectedBuildId"`
		}
		if err := decodeArgs(raw, &in); err != nil {
			return nil, err
		}
		if in.ExpectedBuildID == "" || len(in.ExpectedBuildID) > 80 || strings.ContainsAny(in.ExpectedBuildID, "/\\ \t\r\n") {
			return nil, protocol.E("INVALID_ARGUMENT", "expectedBuildId has invalid format", "")
		}
		return a.Dev.Reload(ctx, in.ExpectedBuildID)
	case "hs2_dev_build":
		if !a.Config.DevEnabled || a.Dev == nil {
			return nil, protocol.E("DEV_DISABLED", "dev build requires devEnabled=true and configured dev test paths", "run hs2-pilot dev setup and enable devEnabled then restart the service")
		}
		var in struct {
			Entry string `json:"entry"`
		}
		if err := decodeArgs(raw, &in); err != nil {
			return nil, err
		}
		return a.Dev.Build(ctx, in.Entry)
	case "hs2_diagnostics_tail":
		if !a.Config.DevEnabled || a.Dev == nil {
			return nil, protocol.E("DEV_DISABLED", "diagnostics require devEnabled=true and configured dev test directory", "run hs2-pilot config set --dev-enabled=true and restart service")
		}
		var in struct {
			After   string   `json:"after"`
			Limit   int      `json:"limit"`
			Levels  []string `json:"levels"`
			Stages  []string `json:"stages"`
			BuildID string   `json:"buildId"`
		}
		if err := decodeArgs(raw, &in); err != nil {
			return nil, err
		}
		if in.Limit == 0 {
			in.Limit = 20
		}
		if in.Limit < 1 || in.Limit > 100 {
			return nil, protocol.E("INVALID_ARGUMENT", "limit must be in [1,100]", "")
		}
		return a.Dev.Diagnostics(ctx, devcfg.DiagnosticsOpts{
			After: in.After, Limit: in.Limit, Levels: in.Levels, Stages: in.Stages, BuildID: in.BuildID,
		})
	case "hs2_dev_diagnose":
		if !a.Config.DevEnabled || a.Dev == nil {
			return nil, protocol.E("DEV_DISABLED", "dev diagnose requires devEnabled=true and configured dev test directory", "run hs2-pilot config set --dev-enabled=true and restart service")
		}
		var in struct {
			TraceID          string `json:"traceId"`
			BuildID          string `json:"buildId"`
			CompareToBuildID string `json:"compareToBuildId"`
			IncludeEvents    *bool  `json:"includeEvents"`
			IncludeState     *bool  `json:"includeState"`
		}
		if err := decodeArgs(raw, &in); err != nil {
			return nil, err
		}
		if strings.ContainsAny(in.TraceID+in.BuildID+in.CompareToBuildID, "\r\n\t ") {
			return nil, protocol.E("INVALID_ARGUMENT", "traceId/buildId/compareToBuildId must not contain whitespace or control characters", "")
		}
		return a.Dev.Diagnose(ctx, devcfg.DiagnoseOpts{
			TraceID: in.TraceID, BuildID: in.BuildID, CompareToBuildID: in.CompareToBuildID,
			IncludeEvents: in.IncludeEvents, IncludeState: in.IncludeState,
		})
	case "hs2_dev_debug_export":
		if !a.Config.DevEnabled || a.Dev == nil {
			return nil, protocol.E("DEV_DISABLED", "debug export requires devEnabled=true and configured dev test directory", "run hs2-pilot config set --dev-enabled=true and restart service")
		}
		var in struct {
			TraceID string `json:"traceId"`
			RunID   string `json:"runId"`
		}
		if err := decodeArgs(raw, &in); err != nil {
			return nil, err
		}
		return a.Dev.DebugExport(ctx, devcfg.DebugExportOpts{TraceID: in.TraceID, RunID: in.RunID})
	case "hs2_runtime_inventory":
		if !a.Config.DevEnabled || a.Dev == nil {
			return nil, protocol.E("DEV_DISABLED", "runtime inventory requires devEnabled=true and configured dev test directory", "run hs2-pilot config set --dev-enabled=true and restart service")
		}
		var in struct{}
		if err := decodeArgs(raw, &in); err != nil {
			return nil, err
		}
		return a.Dev.Inventory(ctx)
	case "hs2_event_tail":
		if !a.Config.DevEnabled || a.Dev == nil {
			return nil, protocol.E("DEV_DISABLED", "event tail requires devEnabled=true and configured dev test directory", "run hs2-pilot config set --dev-enabled=true and restart service")
		}
		var in struct {
			After string   `json:"after"`
			Limit int      `json:"limit"`
			Types []string `json:"types"`
		}
		if err := decodeArgs(raw, &in); err != nil {
			return nil, err
		}
		if in.Limit == 0 {
			in.Limit = 20
		}
		if in.Limit < 1 || in.Limit > 100 {
			return nil, protocol.E("INVALID_ARGUMENT", "limit must be in [1,100]", "")
		}
		return a.Dev.Events(ctx, devcfg.EventOpts{After: in.After, Limit: in.Limit, Types: in.Types})
	case "hs2_dev_versions":
		if !a.Config.DevEnabled || a.Dev == nil {
			return nil, protocol.E("DEV_DISABLED", "dev versions requires devEnabled=true and configured dev test directory", "enable devEnabled and restart service")
		}
		var in struct{}
		if err := decodeArgs(raw, &in); err != nil {
			return nil, err
		}
		return a.Dev.Versions(ctx)
	case "hs2_dev_rollback":
		if !a.Config.DevEnabled || a.Dev == nil {
			return nil, protocol.E("DEV_DISABLED", "dev rollback requires devEnabled=true and configured dev test directory", "enable devEnabled and restart service")
		}
		var in struct {
			BuildID string `json:"buildId"`
		}
		if err := decodeArgs(raw, &in); err != nil {
			return nil, err
		}
		if in.BuildID == "" || len(in.BuildID) > 80 || strings.ContainsAny(in.BuildID, "/\\ \t\r\n") {
			return nil, protocol.E("INVALID_ARGUMENT", "buildId must be a non-empty version identifier (no paths or whitespace)", "")
		}
		return a.Dev.Rollback(ctx, in.BuildID)
	case "hs2_capabilities":
		var in struct{}
		if err := decodeArgs(raw, &in); err != nil {
			return nil, err
		}
		bid := ""
		if a.Bridge != nil {
			bid = a.Bridge.BundleID
		}
		return devcfg.BuildCapabilities(ctx, a.Config, a.Dir, bid), nil
	case "hs2_dev_scaffold":
		if !a.Config.DevEnabled {
			return nil, protocol.E("DEV_DISABLED", "dev scaffold requires devEnabled=true", "set devEnabled=true and restart service")
		}
		var in struct {
			Template string `json:"template"`
			Target   string `json:"target"`
		}
		if err := decodeArgs(raw, &in); err != nil {
			return nil, err
		}
		if in.Template == "" || in.Target == "" {
			return nil, protocol.E("INVALID_ARGUMENT", "template and target are required", "")
		}
		return devcfg.ScaffoldTarget(a.Config, in.Template, in.Target)
	case "hs2_dev_test":
		if !a.Config.DevEnabled || a.Dev == nil {
			return nil, protocol.E("DEV_DISABLED", "dev test requires devEnabled=true and configured dev test directory", "set devEnabled=true and restart service")
		}
		var in struct {
			Suite         string `json:"suite"`
			Scenario      string `json:"scenario"`
			Repeat        int    `json:"repeat"`
			StopOnFailure *bool  `json:"stopOnFailure"`
			TraceID       string `json:"traceId"`
			List          bool   `json:"list"`
			TriggerSource string `json:"triggerSource"`
		}
		if err := decodeArgs(raw, &in); err != nil {
			return nil, err
		}
		if in.Suite != "" && in.Suite != "unit" && in.Suite != "integration" {
			return nil, protocol.E("INVALID_ARGUMENT", "suite must be unit or integration", "")
		}
		if in.Repeat < 0 || in.Repeat > 10 {
			return nil, protocol.E("INVALID_ARGUMENT", "repeat must be in [1,10]", "")
		}
		if in.TriggerSource != "" && in.TriggerSource != "direct" && in.TriggerSource != "physical" {
			return nil, protocol.E("INVALID_ARGUMENT", "triggerSource must be direct or physical", "")
		}
		if strings.ContainsAny(in.TraceID, "\r\n\t ") || len(in.TraceID) > 100 {
			return nil, protocol.E("INVALID_ARGUMENT", "traceId has invalid format", "")
		}
		return a.Dev.Test(ctx, devcfg.TestOpts{
			Suite: in.Suite, Scenario: in.Scenario, Repeat: in.Repeat, StopOnFailure: in.StopOnFailure,
			TraceID: in.TraceID, List: in.List, TriggerSource: in.TriggerSource, Scopes: p.Scopes,
		})
	case "hs2_notify_history":
		if a.Notify == nil {
			return map[string]any{"items": []any{}, "count": 0}, nil
		}
		var in struct {
			Limit int `json:"limit"`
		}
		if err := decodeArgs(raw, &in); err != nil {
			return nil, err
		}
		if in.Limit == 0 {
			in.Limit = 20
		}
		if in.Limit < 1 || in.Limit > 100 {
			return nil, protocol.E("INVALID_ARGUMENT", "limit must be in [1,100]", "")
		}
		return a.Notify.History(in.Limit)
	case "hs2_notify_test":
		if !a.Config.NotifyEnabled || a.Notify == nil {
			return nil, protocol.E("NOTIFY_DISABLED", "notify is disabled or not configured", "enable notifyEnabled and restart service")
		}
		var in struct {
			Title   string `json:"title"`
			Body    string `json:"body"`
			EventID string `json:"eventId"`
		}
		if err := decodeArgs(raw, &in); err != nil {
			return nil, err
		}
		return a.Notify.TestNotify(ctx, in.Title, in.Body, in.EventID)
	}
	return nil, protocol.E("UNKNOWN_OP", "unknown tool", "")
}

func snapshotSummary(s *layout.Snapshot) map[string]any {
	ids := make([]int, len(s.Windows))
	for i, w := range s.Windows {
		ids[i] = w.ID
	}
	return map[string]any{
		"snapshotId": s.ID, "status": s.Status, "windowIds": ids,
		"originalFocusId": s.OriginalFocusID, "expiresAt": s.ExpiresAt.Format(time.RFC3339),
	}
}

func (a *App) health(ctx context.Context) map[string]any {
	report := map[string]any{
		"service":       "online",
		"version":       AppVersion,
		"pid":           os.Getpid(),
		"uptimeSec":     int(time.Since(a.started).Seconds()),
		"hs2Path":       a.Bridge.HS2Path,
		"bundleId":      a.Bridge.BundleID,
		"layoutEnabled": a.Config.LayoutEnabled,
		"devEnabled":    a.Config.DevEnabled,
		"notifyEnabled": a.Config.NotifyEnabled,
		"queue": map[string]any{
			"queued": a.Queue.Queued.Load(), "active": a.Queue.Active.Load(),
			"completed": a.Queue.Completed.Load(), "rejectedBusy": a.Queue.Rejected.Load(),
		},
	}
	cmd := exec.CommandContext(ctx, a.Bridge.HS2Path, "--version")
	out, err := cmd.CombinedOutput()
	if err == nil {
		report["hs2Version"] = strings.TrimSpace(string(out))
	}
	data, berr := a.Bridge.Call(ctx, "health", map[string]any{})
	if berr != nil {
		report["hs2Ok"] = false
		report["capabilityOk"] = false
		ce := &bridge.CallError{}
		if errors.As(berr, &ce) {
			report["error"] = map[string]any{"code": ce.Code, "message": ce.Message, "recovery": ce.Recovery}
		} else {
			report["error"] = map[string]any{"code": "BRIDGE_ERROR", "message": berr.Error()}
		}
		return report
	}
	report["hs2Ok"] = true
	m, _ := data.(map[string]any)
	report["capabilities"] = m
	ax, ok := m["accessibility"].(bool)
	report["capabilityOk"] = ok && ax
	return report
}
